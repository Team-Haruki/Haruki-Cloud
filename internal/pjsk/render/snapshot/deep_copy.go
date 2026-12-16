package snapshot

import (
	"fmt"
	"reflect"
	"sync"
)

// referenceFreeTypes caches whether a type can be copied by plain assignment,
// i.e. reaches no slice, pointer, map or interface storage.
var referenceFreeTypes sync.Map // reflect.Type -> bool

func isReferenceFree(t reflect.Type) bool {
	if cached, ok := referenceFreeTypes.Load(t); ok {
		return cached.(bool)
	}
	free := true
	switch t.Kind() {
	case reflect.Slice, reflect.Pointer, reflect.Map, reflect.Interface, reflect.Chan, reflect.Func, reflect.UnsafePointer:
		free = false
	case reflect.Array:
		free = isReferenceFree(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if !isReferenceFree(t.Field(i).Type) {
				free = false
				break
			}
		}
	}
	referenceFreeTypes.Store(t, free)
	return free
}

// deepCopyInto replaces every slice, pointer and map reachable from the
// addressable value v (which holds a shallow copy) with fresh storage holding
// deep copies, preserving nil versus empty. It reports an error for storage
// it cannot copy: unexported reference fields, channels and functions.
func deepCopyInto(v reflect.Value) error {
	t := v.Type()
	if isReferenceFree(t) {
		return nil
	}
	switch t.Kind() {
	case reflect.Slice:
		if v.IsNil() {
			return nil
		}
		copied := reflect.MakeSlice(t, v.Len(), v.Len())
		reflect.Copy(copied, v)
		if !isReferenceFree(t.Elem()) {
			for i := range copied.Len() {
				if err := deepCopyInto(copied.Index(i)); err != nil {
					return err
				}
			}
		}
		v.Set(copied)
	case reflect.Array:
		for i := range v.Len() {
			if err := deepCopyInto(v.Index(i)); err != nil {
				return err
			}
		}
	case reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		copied := reflect.New(t.Elem())
		copied.Elem().Set(v.Elem())
		if err := deepCopyInto(copied.Elem()); err != nil {
			return err
		}
		v.Set(copied)
	case reflect.Map:
		if v.IsNil() {
			return nil
		}
		copied := reflect.MakeMapWithSize(t, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			key := reflect.New(t.Key()).Elem()
			key.Set(iter.Key())
			if err := deepCopyInto(key); err != nil {
				return err
			}
			value := reflect.New(t.Elem()).Elem()
			value.Set(iter.Value())
			if err := deepCopyInto(value); err != nil {
				return err
			}
			copied.SetMapIndex(key, value)
		}
		v.Set(copied)
	case reflect.Interface:
		if v.IsNil() {
			return nil
		}
		concrete := reflect.New(v.Elem().Type()).Elem()
		concrete.Set(v.Elem())
		if err := deepCopyInto(concrete); err != nil {
			return err
		}
		v.Set(concrete)
	case reflect.Struct:
		for i := range t.NumField() {
			field := t.Field(i)
			if isReferenceFree(field.Type) {
				continue
			}
			if !field.IsExported() {
				return fmt.Errorf("deep copy: unexported field %s.%s holds references", t, field.Name)
			}
			if err := deepCopyInto(v.Field(i)); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("deep copy: unsupported kind %s", t.Kind())
	}
	return nil
}
