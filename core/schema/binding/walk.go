package binding

import (
	"fmt"
	"reflect"
	"strings"
	"time"
)

// ============================================================================
// STRUCT WALKER (struct -> (path, value) pairs)
// ============================================================================
//
// WalkStructFields is the write-path counterpart to the Bind read path: it
// walks an anansi-tagged struct once and returns each field as a
// (schema path, normalized value) pair. Container population consumes the
// pairs, writing them straight into the container's typed slots with no map
// intermediate.
//
// Rules:
//   - Default tag chain [anansi]; the first non-empty, non-"-" value names
//     the field.
//   - Anonymous struct embeds are flattened; unexported fields are skipped.
//   - partial=true: system-embedded fields and zero-valued fields are skipped.
//   - partial=false: zero-valued fields carrying `omitempty` are skipped.
//   - Nested structs normalize to map[string]any (recursively, non-partial);
//     dotted tag paths nest inside those maps.

// FieldValue pairs a tagged struct field's schema path with its normalized
// value.
type FieldValue struct {
	Path  string
	Value any
}

// WalkStructFields walks s and returns each anansi-tagged field as a
// (path, value) pair without materializing a map.
func WalkStructFields(s any, partial bool) ([]FieldValue, error) {
	rv := reflect.ValueOf(s)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, nil
		}
		rv = rv.Elem()
	}

	if rv.Kind() != reflect.Struct {
		return nil, ErrBindInvalidTargetType.WithMessagef("expected struct, got %T", s)
	}

	fields, err := bindFieldsFor(rv.Type(), "")
	if err != nil {
		return nil, err
	}

	out := make([]FieldValue, 0, len(fields))
	for i := range fields {
		fInfo := &fields[i]
		if partial && fInfo.isSystemEmbed {
			continue
		}

		fv := rv.FieldByIndex(fInfo.index)
		if !fv.CanInterface() {
			// Reachable only through unexported embeds; skipping is strictly
			// safer than panicking on Interface() here.
			continue
		}
		if (partial && fv.IsZero()) || (!partial && fInfo.omitEmpty && fv.IsZero()) {
			continue
		}

		value, err := convertWalkValue(fv.Interface())
		if err != nil {
			return nil, err
		}
		out = append(out, FieldValue{Path: fInfo.name, Value: value})
	}
	return out, nil
}

// NormalizeValue converts an arbitrary Go value into the document form the
// struct walker produces: scalars pass through, pointers unwrap, nested structs
// become maps, and slices/maps convert element-wise. It is the exported entry
// point for consumers that need the walker's value semantics without walking a
// whole struct (e.g. the schema-driven JSON plan's dynamic-value nodes).
func NormalizeValue(v any) (any, error) {
	return convertWalkValue(v)
}

// convertWalkValue normalizes a struct field value into its document form:
// scalars and times pass through, pointers unwrap, nested structs become
// maps, and slices/maps convert element-wise.
func convertWalkValue(v any) (any, error) {
	if v == nil {
		return nil, nil
	}

	switch val := v.(type) {
	case string, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64, bool, time.Time:
		return val, nil
	}

	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, nil
		}
		rv = rv.Elem()
		v = rv.Interface()
	}

	if _, ok := v.(time.Time); ok {
		return v, nil
	}

	switch rv.Kind() {
	case reflect.String:
		return rv.String(), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int(), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return rv.Uint(), nil
	case reflect.Float32, reflect.Float64:
		return rv.Float(), nil
	case reflect.Bool:
		return rv.Bool(), nil

	case reflect.Map:
		ret := make(map[string]any, rv.Len())
		for _, key := range rv.MapKeys() {
			k := fmt.Sprintf("%v", key.Interface())
			elem, err := convertWalkValue(rv.MapIndex(key).Interface())
			if err != nil {
				return nil, err
			}
			ret[k] = elem
		}
		return ret, nil

	case reflect.Struct:
		return walkStructToMap(v)

	case reflect.Slice:
		ret := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			elem, err := convertWalkValue(rv.Index(i).Interface())
			if err != nil {
				return nil, err
			}
			ret[i] = elem
		}
		return ret, nil

	default:
		return v, nil
	}
}

// walkStructToMap materializes an anansi-tagged struct as a map, splitting
// dotted tag paths into nested maps. Used for nested struct values, which
// always walk non-partial (system fields preserved for the caller to route).
func walkStructToMap(s any) (map[string]any, error) {
	values, err := WalkStructFields(s, false)
	if err != nil {
		return nil, err
	}

	docData := make(map[string]any, len(values))
	for _, fv := range values {
		if err := setWalkNestedMap(docData, fv.Path, fv.Value); err != nil {
			return nil, err
		}
	}
	return docData, nil
}

func setWalkNestedMap(data map[string]any, path string, value any) error {
	parts := strings.Split(path, ".")
	current := data
	for i, part := range parts {
		if i == len(parts)-1 {
			current[part] = value
			return nil
		}
		next, ok := current[part]
		if !ok {
			next = make(map[string]any)
			current[part] = next
		}
		m, ok := next.(map[string]any)
		if !ok {
			return ErrBindCannotTraverse.WithPath(path)
		}
		current = m
	}
	return nil
}
