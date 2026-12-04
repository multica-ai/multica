//go:build personal

package pgxpool

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"modernc.org/sqlite"
)

func init() {
	functions := map[string]struct {
		arguments int32
		pure      bool
		call      func([]driver.Value) (driver.Value, error)
	}{
		"native_now":      {0, false, func(_ []driver.Value) (driver.Value, error) { return formatTime(time.Now()), nil }},
		"gen_random_uuid": {0, false, func(_ []driver.Value) (driver.Value, error) { return uuid.NewString(), nil }},
		"native_uuid": {1, true, func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil {
				return nil, nil
			}
			value, err := uuid.Parse(fmt.Sprint(args[0]))
			if err != nil {
				return nil, fmt.Errorf("invalid UUID value")
			}
			return value.String(), nil
		}},
		"native_bool": {1, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil {
				return nil, nil
			}
			switch strings.ToLower(fmt.Sprint(a[0])) {
			case "true", "t", "1", "yes", "on":
				return int64(1), nil
			case "false", "f", "0", "no", "off":
				return int64(0), nil
			}
			return nil, fmt.Errorf("invalid boolean input")
		}},
		"native_json_typeof": {1, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil {
				return nil, nil
			}
			v, err := jsonValue(a[0])
			if err != nil {
				return nil, err
			}
			switch v.(type) {
			case nil:
				return "null", nil
			case bool:
				return "boolean", nil
			case json.Number:
				return "number", nil
			case string:
				return "string", nil
			case []any:
				return "array", nil
			default:
				return "object", nil
			}
		}},
		"native_has_key": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			v, err := jsonValue(a[0])
			if err != nil {
				return nil, err
			}
			switch v := v.(type) {
			case map[string]any:
				_, ok := v[fmt.Sprint(a[1])]
				return integerBool(ok), nil
			case []any:
				for _, x := range v {
					if reflect.DeepEqual(x, a[1]) {
						return int64(1), nil
					}
				}
			}
			return int64(0), nil
		}},
		"native_contains": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			left, err := jsonValue(a[0])
			if err != nil {
				return nil, err
			}
			right, err := jsonValue(a[1])
			if err != nil {
				return nil, err
			}
			return integerBool(contains(left, right)), nil
		}},
		"native_overlaps": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			left, err := jsonValue(a[0])
			if err != nil {
				return nil, err
			}
			right, err := jsonValue(a[1])
			if err != nil {
				return nil, err
			}
			l, lok := left.([]any)
			r, rok := right.([]any)
			if !lok || !rok {
				return nil, fmt.Errorf("array overlap requires arrays")
			}
			for _, x := range l {
				for _, y := range r {
					if reflect.DeepEqual(x, y) {
						return int64(1), nil
					}
				}
			}
			return int64(0), nil
		}},
		"native_array_remove": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil {
				return nil, nil
			}
			value, err := jsonValue(a[0])
			if err != nil {
				return nil, err
			}
			list, ok := value.([]any)
			if !ok {
				return nil, fmt.Errorf("array_remove requires an array")
			}
			out := make([]any, 0, len(list))
			for _, item := range list {
				if !reflect.DeepEqual(item, a[1]) {
					out = append(out, item)
				}
			}
			return jsonText(out)
		}},
		"native_json_concat": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			left, err := jsonValue(a[0])
			if err != nil {
				return nil, err
			}
			right, err := jsonValue(a[1])
			if err != nil {
				return nil, err
			}
			l, lok := left.(map[string]any)
			r, rok := right.(map[string]any)
			if lok && rok {
				for key, value := range r {
					l[key] = value
				}
				return jsonText(l)
			}
			la, ok := left.([]any)
			if !ok {
				la = []any{left}
			}
			ra, ok := right.([]any)
			if !ok {
				ra = []any{right}
			}
			return jsonText(append(la, ra...))
		}},
		"native_json_delete": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			value, err := jsonValue(a[0])
			if err != nil {
				return nil, err
			}
			if object, ok := value.(map[string]any); ok {
				delete(object, fmt.Sprint(a[1]))
				return jsonText(object)
			}
			if array, ok := value.([]any); ok {
				switch key := a[1].(type) {
				case int64:
					index := int(key)
					if index < 0 {
						index += len(array)
					}
					if index >= 0 && index < len(array) {
						array = append(array[:index], array[index+1:]...)
					}
				case string:
					out := make([]any, 0, len(array))
					for _, item := range array {
						if !reflect.DeepEqual(item, key) {
							out = append(out, item)
						}
					}
					array = out
				}
				return jsonText(array)
			}
			return nil, fmt.Errorf("cannot delete from a JSON scalar")
		}},
		"native_regex": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			ok, err := regexp.MatchString(fmt.Sprint(a[1]), fmt.Sprint(a[0]))
			return integerBool(ok), err
		}},
		"native_json_set": {-1, true, setJSONValue},
		"hashtextextended": {2, true, func(a []driver.Value) (driver.Value, error) {
			h := fnv.New64a()
			fmt.Fprint(h, a[0], ":", a[1])
			return int64(h.Sum64()), nil
		}},
		"hashtext": {1, true, func(a []driver.Value) (driver.Value, error) {
			h := fnv.New32a()
			fmt.Fprint(h, a[0])
			return int64(int32(h.Sum32())), nil
		}},
		"native_dateadd": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			t, err := timestamp(a[0])
			if err != nil {
				return nil, err
			}
			seconds, err := number(a[1])
			if err != nil {
				return nil, err
			}
			return formatTime(t.Add(time.Duration(seconds * float64(time.Second)))), nil
		}},
		"native_diff": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			l, err := timestamp(a[0])
			if err != nil {
				return nil, err
			}
			r, err := timestamp(a[1])
			if err != nil {
				return nil, err
			}
			return l.Sub(r).Seconds(), nil
		}},
		"native_interval": {1, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil {
				return nil, nil
			}
			switch value := a[0].(type) {
			case int64:
				return float64(value), nil
			case float64:
				return value, nil
			}
			parts := strings.Fields(fmt.Sprint(a[0]))
			if len(parts) != 2 {
				return nil, fmt.Errorf("invalid interval")
			}
			n, err := strconv.ParseFloat(parts[0], 64)
			if err != nil {
				return nil, err
			}
			switch strings.TrimSuffix(strings.ToLower(parts[1]), "s") {
			case "microsecond":
				return n / 1e6, nil
			case "millisecond":
				return n / 1e3, nil
			case "second":
				return n, nil
			case "minute":
				return n * 60, nil
			case "hour":
				return n * 3600, nil
			case "day":
				return n * 86400, nil
			case "week":
				return n * 604800, nil
			}
			return nil, fmt.Errorf("unsupported interval unit %q", parts[1])
		}},
		"native_epoch": {1, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil {
				return nil, nil
			}
			switch v := a[0].(type) {
			case int64:
				return float64(v), nil
			case float64:
				return v, nil
			}
			t, err := timestamp(a[0])
			if err != nil {
				return nil, err
			}
			return float64(t.UnixMicro()) / 1e6, nil
		}},
		"native_date_trunc": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[1] == nil {
				return nil, nil
			}
			t, err := timestamp(a[1])
			if err != nil {
				return nil, err
			}
			t = t.UTC()
			switch strings.ToLower(fmt.Sprint(a[0])) {
			case "hour":
				t = t.Truncate(time.Hour)
			case "day":
				t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
			case "week":
				t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
				t = t.AddDate(0, 0, -(int(t.Weekday())+6)%7)
			case "month":
				t = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
			case "year":
				t = time.Date(t.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
			default:
				return nil, fmt.Errorf("unsupported date_trunc unit")
			}
			return formatTime(t), nil
		}},
		"native_timestamp": {1, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil {
				return nil, nil
			}
			value, err := timestamp(a[0])
			if err != nil {
				return nil, err
			}
			return formatTime(value), nil
		}},
		"native_at_timezone": {3, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			t, err := timestamp(a[0])
			if err != nil {
				return nil, err
			}
			location, err := time.LoadLocation(fmt.Sprint(a[1]))
			if err != nil {
				return nil, err
			}
			if a[2] == int64(1) {
				return formatTime(time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), location)), nil
			}
			return t.In(location).Format("2006-01-02 15:04:05.000000"), nil
		}},
		"get_byte": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			var data []byte
			switch v := a[0].(type) {
			case []byte:
				data = v
			case string:
				data = []byte(v)
			default:
				return nil, fmt.Errorf("get_byte requires bytes")
			}
			index, err := number(a[1])
			if err != nil {
				return nil, err
			}
			i := int(index)
			if i < 0 || i >= len(data) {
				return nil, fmt.Errorf("byte index out of range")
			}
			return int64(data[i]), nil
		}},
		"convert_to": {2, true, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil {
				return nil, nil
			}
			if !strings.EqualFold(fmt.Sprint(a[1]), "UTF8") {
				return nil, fmt.Errorf("only UTF8 is supported")
			}
			return []byte(fmt.Sprint(a[0])), nil
		}},
	}
	for name, function := range functions {
		call := function.call
		err := sqlite.RegisterFunction(name, &sqlite.FunctionImpl{NArgs: function.arguments, Deterministic: function.pure, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) { return call(args) }})
		if err != nil {
			panic(err)
		}
	}
	for _, name := range []string{"greatest", "least"} {
		minimum := name == "least"
		if err := sqlite.RegisterFunction(name, &sqlite.FunctionImpl{NArgs: -1, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			var result driver.Value
			for _, value := range args {
				if value == nil {
					continue
				}
				if result == nil {
					result = value
					continue
				}
				l, lerr := number(value)
				r, rerr := number(result)
				less := false
				if lerr == nil && rerr == nil {
					less = l < r
				} else {
					less = fmt.Sprint(value) < fmt.Sprint(result)
				}
				if less == minimum {
					result = value
				}
			}
			return result, nil
		}}); err != nil {
			panic(err)
		}
	}
}

func integerBool(value bool) int64 {
	if value {
		return 1
	}
	return 0
}
func formatTime(value time.Time) string {
	return value.UTC().Format("2006-01-02 15:04:05.000000-07:00")
}
func number(value any) (float64, error) {
	switch v := value.(type) {
	case int64:
		return float64(v), nil
	case float64:
		return v, nil
	}
	return strconv.ParseFloat(fmt.Sprint(value), 64)
}
func jsonValue(value any) (any, error) {
	var data []byte
	switch v := value.(type) {
	case string:
		data = []byte(v)
	case []byte:
		data = v
	default:
		return nil, fmt.Errorf("expected JSON text, got %T", value)
	}
	var out any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	err := decoder.Decode(&out)
	return out, err
}
func jsonText(value any) (driver.Value, error) {
	data, err := json.Marshal(value)
	return string(data), err
}
func contains(left, right any) bool {
	switch r := right.(type) {
	case map[string]any:
		l, ok := left.(map[string]any)
		if !ok {
			return false
		}
		for key, value := range r {
			actual, ok := l[key]
			if !ok || !contains(actual, value) {
				return false
			}
		}
		return true
	case []any:
		l, ok := left.([]any)
		if !ok {
			return false
		}
		for _, wanted := range r {
			found := false
			for _, actual := range l {
				if contains(actual, wanted) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	case json.Number:
		l, ok := left.(json.Number)
		if !ok {
			return false
		}
		ln, lerr := strconv.ParseFloat(string(l), 64)
		rn, rerr := strconv.ParseFloat(string(r), 64)
		return lerr == nil && rerr == nil && !math.IsNaN(ln) && ln == rn
	default:
		if list, ok := left.([]any); ok {
			for _, value := range list {
				if reflect.DeepEqual(value, right) {
					return true
				}
			}
		}
		return reflect.DeepEqual(left, right)
	}
}

func setJSONValue(args []driver.Value) (driver.Value, error) {
	if len(args) < 3 || len(args) > 4 {
		return nil, fmt.Errorf("jsonb_set requires three or four arguments")
	}
	for _, value := range args {
		if value == nil {
			return nil, nil
		}
	}
	target, err := jsonValue(args[0])
	if err != nil {
		return nil, err
	}
	rawPath, err := jsonValue(args[1])
	if err != nil {
		return nil, err
	}
	path, ok := rawPath.([]any)
	if !ok {
		return nil, fmt.Errorf("jsonb_set requires an array path")
	}
	value, err := jsonValue(args[2])
	if err != nil {
		return nil, err
	}
	create := len(args) < 4 || fmt.Sprint(args[3]) == "1" || fmt.Sprint(args[3]) == "true"
	result, err := setJSONPath(target, path, value, create)
	if err != nil {
		return nil, err
	}
	return jsonText(result)
}

func setJSONPath(target any, path []any, value any, create bool) (any, error) {
	if len(path) == 0 {
		return target, nil
	}
	key := fmt.Sprint(path[0])
	switch container := target.(type) {
	case map[string]any:
		previous, exists := container[key]
		if len(path) == 1 {
			if exists || create {
				container[key] = value
			}
		} else if exists {
			updated, err := setJSONPath(previous, path[1:], value, create)
			if err != nil {
				return nil, err
			}
			container[key] = updated
		}
		return container, nil
	case []any:
		index, err := strconv.Atoi(key)
		if err != nil {
			return nil, fmt.Errorf("JSON array path must be an integer")
		}
		if index < 0 {
			index += len(container)
		}
		if index < 0 || index >= len(container) {
			if len(path) == 1 && create {
				if index < 0 {
					container = append([]any{value}, container...)
				} else {
					container = append(container, value)
				}
			}
			return container, nil
		}
		if len(path) == 1 {
			container[index] = value
		} else {
			updated, err := setJSONPath(container[index], path[1:], value, create)
			if err != nil {
				return nil, err
			}
			container[index] = updated
		}
		return container, nil
	default:
		return target, nil
	}
}
