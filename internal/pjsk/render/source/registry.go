package source

import (
	"reflect"

	renderregion "haruki-cloud/internal/pjsk/region"
)

type Regioned interface {
	DefaultRegion() renderregion.Value
}

type Registry[T Regioned] struct {
	defaultRegion renderregion.Value
	sources       map[renderregion.Value]T
	// order lists registered regions in first-registration order. Sources are
	// always read back through sources, so replacing a region's source keeps
	// its original position while OrderedSources and fallbacks observe the
	// replacement instead of the stale value.
	order []renderregion.Value
}

func NewRegistry[T Regioned](defaultRegion renderregion.Value) *Registry[T] {
	return &Registry[T]{
		defaultRegion: renderregion.Normalize(defaultRegion.String()),
		sources:       make(map[renderregion.Value]T),
	}
}

func NormalizeRegion(value renderregion.Value) renderregion.Value {
	return renderregion.Normalize(value.String())
}

func (r *Registry[T]) RegisterSource(src T) {
	if isNilValue(src) {
		return
	}

	region := NormalizeRegion(src.DefaultRegion())
	if region.IsZero() {
		region = r.ResolveRegion(renderregion.Unknown)
	}
	if _, ok := r.sources[region]; !ok {
		r.order = append(r.order, region)
	}
	r.sources[region] = src
	if r.defaultRegion.IsZero() {
		r.defaultRegion = region
	}
}

func (r *Registry[T]) ResolveRegion(requested renderregion.Value) renderregion.Value {
	if normalized := NormalizeRegion(requested); !normalized.IsZero() {
		return normalized
	}
	if !r.defaultRegion.IsZero() {
		return r.defaultRegion
	}
	for _, src := range r.orderedSources() {
		if normalized := NormalizeRegion(src.DefaultRegion()); !normalized.IsZero() {
			return normalized
		}
	}
	return renderregion.JP
}

func (r *Registry[T]) SourceForRegion(region renderregion.Value) (T, bool) {
	normalized := NormalizeRegion(region)
	if !normalized.IsZero() {
		if src, ok := r.sources[normalized]; ok && !isNilValue(src) {
			return src, true
		}
		var zero T
		return zero, false
	}

	normalized = r.ResolveRegion(region)
	if src, ok := r.sources[normalized]; ok && !isNilValue(src) {
		return src, true
	}
	if ordered := r.orderedSources(); len(ordered) > 0 {
		return ordered[0], true
	}

	var zero T
	return zero, false
}

func (r *Registry[T]) OrderedSources() []T {
	if r == nil {
		return nil
	}
	return r.orderedSources()
}

func (r *Registry[T]) orderedSources() []T {
	if len(r.order) == 0 {
		return nil
	}
	out := make([]T, 0, len(r.order))
	for _, region := range r.order {
		if src, ok := r.sources[region]; ok && !isNilValue(src) {
			out = append(out, src)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isNilValue(value any) bool {
	if value == nil {
		return true
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
