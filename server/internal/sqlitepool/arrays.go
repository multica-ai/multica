//go:build personal

package pgxpool

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strconv"

	"modernc.org/sqlite"
)

func init() {
	if err := sqlite.RegisterFunction("array_position", &sqlite.FunctionImpl{NArgs: 2, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		items, err := arrayValue(args[0])
		if err != nil {
			return nil, err
		}
		for i, item := range items {
			if item == arrayScalar(args[1]) {
				return int64(i + 1), nil
			}
		}
		return nil, nil
	}}); err != nil {
		panic(err)
	}
	if err := sqlite.RegisterFunction("native_series", &sqlite.FunctionImpl{NArgs: 3, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		values := make([]int64, 3)
		for i, arg := range args {
			if arg == nil {
				return nil, nil
			}
			value, err := strconv.ParseInt(fmt.Sprint(arg), 10, 64)
			if err != nil {
				return nil, err
			}
			values[i] = value
		}
		start, end, step := values[0], values[1], values[2]
		if step == 0 {
			return nil, fmt.Errorf("series step cannot be zero")
		}
		out := []int64{}
		for value := start; (step > 0 && value <= end) || (step < 0 && value >= end); value += step {
			out = append(out, value)
		}
		return jsonText(out)
	}}); err != nil {
		panic(err)
	}
	for _, name := range []string{"array_concat", "native_array_concat"} {
		if err := sqlite.RegisterFunction(name, &sqlite.FunctionImpl{NArgs: -1, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			var values []any
			for _, arg := range args {
				part, err := arrayValue(arg)
				if err != nil {
					return nil, err
				}
				values = append(values, part...)
			}
			if values == nil {
				values = []any{}
			}
			return jsonText(values)
		}}); err != nil {
			panic(err)
		}
	}
	for _, name := range []string{"native_array_append", "native_array_prepend"} {
		prepend := name == "native_array_prepend"
		if err := sqlite.RegisterFunction(name, &sqlite.FunctionImpl{NArgs: 2, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			array, value := args[0], args[1]
			if prepend {
				array, value = args[1], args[0]
			}
			values, err := arrayValue(array)
			if err != nil {
				return nil, err
			}
			item := arrayScalar(value)
			if prepend {
				values = append([]any{item}, values...)
			} else {
				values = append(values, item)
			}
			return jsonText(values)
		}}); err != nil {
			panic(err)
		}
	}
	if err := sqlite.RegisterFunction("native_array_at", &sqlite.FunctionImpl{NArgs: 2, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if args[0] == nil || args[1] == nil {
			return nil, nil
		}
		values, err := arrayValue(args[0])
		if err != nil {
			return nil, err
		}
		index, err := strconv.Atoi(fmt.Sprint(args[1]))
		if err != nil {
			return nil, err
		}
		if index < 0 || index >= len(values) {
			return nil, nil
		}
		switch value := values[index].(type) {
		case nil:
			return nil, nil
		case string:
			return value, nil
		case bool:
			return integerBool(value), nil
		case json.Number:
			if integer, err := strconv.ParseInt(string(value), 10, 64); err == nil {
				return integer, nil
			}
			return strconv.ParseFloat(string(value), 64)
		default:
			return jsonText(value)
		}
	}}); err != nil {
		panic(err)
	}
	if err := sqlite.RegisterFunction("jsonb_strip_nulls", &sqlite.FunctionImpl{NArgs: 1, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if args[0] == nil {
			return nil, nil
		}
		value, err := jsonValue(args[0])
		if err != nil {
			return nil, err
		}
		return jsonText(stripJSONNulls(value))
	}}); err != nil {
		panic(err)
	}
}

func arrayValue(value any) ([]any, error) {
	if value == nil {
		return nil, nil
	}
	decoded, err := jsonValue(value)
	if err != nil {
		return nil, err
	}
	values, ok := decoded.([]any)
	if !ok {
		return nil, fmt.Errorf("expected a native SQL array")
	}
	return values, nil
}

func arrayScalar(value any) any {
	switch value := value.(type) {
	case int64:
		return json.Number(strconv.FormatInt(value, 10))
	case float64:
		return json.Number(strconv.FormatFloat(value, 'g', -1, 64))
	}
	return value
}

func stripJSONNulls(value any) any {
	switch object := value.(type) {
	case map[string]any:
		for key, item := range object {
			if item == nil {
				delete(object, key)
			} else {
				object[key] = stripJSONNulls(item)
			}
		}
	case []any:
		for i, item := range object {
			object[i] = stripJSONNulls(item)
		}
	}
	return value
}
