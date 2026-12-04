//go:build personal

package pgxpool

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"modernc.org/sqlite"
)

func init() {
	if err := sqlite.RegisterFunction("native_json_timestamp", &sqlite.FunctionImpl{NArgs: 1, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if args[0] == nil {
			return nil, nil
		}
		value, err := timestamp(args[0])
		if err != nil {
			return nil, err
		}
		return value.UTC().Format(time.RFC3339Nano), nil
	}}); err != nil {
		panic(err)
	}
	for _, name := range []string{"native_json_element", "native_json_element_text"} {
		text := name == "native_json_element_text"
		if err := sqlite.RegisterFunction(name, &sqlite.FunctionImpl{NArgs: 2, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			kind := fmt.Sprint(args[1])
			if text {
				switch kind {
				case "null":
					return nil, nil
				case "true", "false":
					return kind, nil
				case "text":
					return args[0], nil
				default:
					if args[0] == nil {
						return nil, nil
					}
					return fmt.Sprint(args[0]), nil
				}
			}
			switch kind {
			case "null", "true", "false":
				return kind, nil
			case "text":
				return jsonText(args[0])
			default:
				if args[0] == nil {
					return nil, nil
				}
				return fmt.Sprint(args[0]), nil
			}
		}}); err != nil {
			panic(err)
		}
	}
	if err := sqlite.RegisterFunction("native_json_text", &sqlite.FunctionImpl{NArgs: 3, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if args[0] == nil || args[1] == nil {
			return nil, nil
		}
		value, err := jsonValue(args[0])
		if err != nil {
			return nil, err
		}
		mode := fmt.Sprint(args[2])
		path := []any{arrayScalar(args[1])}
		if mode != "0" {
			decoded, err := jsonValue(args[1])
			if err != nil {
				return nil, err
			}
			var ok bool
			path, ok = decoded.([]any)
			if !ok {
				return nil, fmt.Errorf("expected a JSON path array")
			}
		}
		for _, key := range path {
			switch container := value.(type) {
			case map[string]any:
				name, ok := key.(string)
				if !ok {
					return nil, nil
				}
				value, ok = container[name]
				if !ok {
					return nil, nil
				}
			case []any:
				var index int
				switch k := key.(type) {
				case json.Number:
					index, err = strconv.Atoi(string(k))
				case string:
					if mode != "2" {
						return nil, nil
					}
					index, err = strconv.Atoi(k)
				default:
					return nil, nil
				}
				if err != nil {
					return nil, nil
				}
				if index < 0 {
					index += len(container)
				}
				if index < 0 || index >= len(container) {
					return nil, nil
				}
				value = container[index]
			default:
				return nil, nil
			}
		}
		switch result := value.(type) {
		case nil:
			return nil, nil
		case string:
			return result, nil
		case bool:
			if result {
				return "true", nil
			}
			return "false", nil
		case json.Number:
			return string(result), nil
		default:
			return jsonText(result)
		}
	}}); err != nil {
		panic(err)
	}
	if err := sqlite.RegisterFunction("native_extract", &sqlite.FunctionImpl{NArgs: 2, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if args[0] == nil || args[1] == nil {
			return nil, nil
		}
		t, err := timestamp(args[1])
		if err != nil {
			return nil, err
		}
		switch fmt.Sprint(args[0]) {
		case "hour":
			return int64(t.Hour()), nil
		case "minute":
			return int64(t.Minute()), nil
		case "second":
			return float64(t.Second()) + float64(t.Nanosecond())/1e9, nil
		case "day":
			return int64(t.Day()), nil
		case "month":
			return int64(t.Month()), nil
		case "year":
			return int64(t.Year()), nil
		case "dow":
			return int64(t.Weekday()), nil
		case "isodow":
			return int64((int(t.Weekday())+6)%7 + 1), nil
		case "doy":
			return int64(t.YearDay()), nil
		case "week":
			_, week := t.ISOWeek()
			return int64(week), nil
		case "quarter":
			return int64((int(t.Month())-1)/3 + 1), nil
		default:
			return nil, fmt.Errorf("unsupported timestamp extraction")
		}
	}}); err != nil {
		panic(err)
	}
}
