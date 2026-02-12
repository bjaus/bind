// Package bind provides a lightweight dependency injection container using context.
//
// Values are registered with With() and retrieved with Get(), Lookup(), MustGet(), or Require().
// For automatic struct field injection, use Inject().
package bind

import (
	"context"
	"fmt"
	"reflect"
	"sync"
)

// binding holds a registered dependency.
type binding struct {
	value      any
	targetType reflect.Type // nil = use concrete type, non-nil = interface type
	provider   func() (any, error)
	once       *sync.Once // for singletons
	cached     any
	cachedErr  error
}

// contextKey is the key for storing bindings in context.
type contextKey struct{}

// bindings is the container stored in context.
type bindings struct {
	items []binding
	cache map[reflect.Type]any
	mu    sync.RWMutex
}

// Option configures the binding container.
type Option func(*bindings)

// Value registers a concrete value for injection.
//
//	bind.Value(db)  // *sql.DB
//	bind.Value(cfg) // *Config
func Value(value any) Option {
	return func(b *bindings) {
		b.items = append(b.items, binding{value: value})
	}
}

// Interface registers a value to satisfy an interface type.
// The iface parameter should be a nil pointer to the interface: (*Cache)(nil)
//
//	bind.Interface(redisClient, (*Cache)(nil))
func Interface(value any, iface any) Option {
	ifaceType := reflect.TypeOf(iface)
	if ifaceType.Kind() == reflect.Pointer {
		ifaceType = ifaceType.Elem()
	}
	return func(b *bindings) {
		b.items = append(b.items, binding{
			value:      value,
			targetType: ifaceType,
		})
	}
}

// Provider registers a lazy provider function.
// The provider is called each time the dependency is requested.
//
//	bind.Provider(func() (*sql.DB, error) {
//	    return sql.Open("postgres", dsn)
//	})
func Provider[T any](provider func() (T, error)) Option {
	return func(b *bindings) {
		b.items = append(b.items, binding{
			targetType: reflect.TypeFor[T](),
			provider: func() (any, error) {
				return provider()
			},
		})
	}
}

// Singleton registers a lazy provider that's called once and cached.
//
//	bind.Singleton(func() (*sql.DB, error) {
//	    return sql.Open("postgres", dsn)
//	})
func Singleton[T any](provider func() (T, error)) Option {
	return func(b *bindings) {
		b.items = append(b.items, binding{
			targetType: reflect.TypeFor[T](),
			provider: func() (any, error) {
				return provider()
			},
			once: &sync.Once{},
		})
	}
}

// With returns a context with the given bindings.
// If bindings already exist in context, new bindings are added to them.
//
//	ctx = bind.With(ctx, bind.Value(&Config{}))
//	ctx = bind.With(ctx, bind.Singleton(newDB)) // adds to existing
func With(ctx context.Context, opts ...Option) context.Context {
	b, ok := ctx.Value(contextKey{}).(*bindings)
	if !ok || b == nil {
		b = &bindings{
			cache: make(map[reflect.Type]any),
		}
	}
	for _, opt := range opts {
		opt(b)
	}
	return context.WithValue(ctx, contextKey{}, b)
}

// Get retrieves a dependency from context.
// Returns the zero value if not found.
//
//	cfg := bind.Get[*Config](ctx)
func Get[T any](ctx context.Context) T {
	val, _ := Lookup[T](ctx)
	return val
}

// Lookup retrieves a dependency from context.
// Returns (value, true) if found, (zero, false) otherwise.
//
//	if cfg, ok := bind.Lookup[*Config](ctx); ok {
//	    // use cfg
//	}
func Lookup[T any](ctx context.Context) (T, bool) {
	var zero T
	b, ok := ctx.Value(contextKey{}).(*bindings)
	if !ok || b == nil {
		return zero, false
	}

	targetType := reflect.TypeFor[T]()

	b.mu.RLock()
	if cached, ok := b.cache[targetType]; ok {
		b.mu.RUnlock()
		return cached.(T), true
	}
	b.mu.RUnlock()

	// Find matching binding.
	for i := range b.items {
		item := &b.items[i]
		var valType reflect.Type
		if item.targetType != nil {
			valType = item.targetType
		} else if item.value != nil {
			valType = reflect.TypeOf(item.value)
		}

		// Check for exact match or interface satisfaction.
		if valType == targetType || (targetType.Kind() == reflect.Interface && valType != nil && valType.Implements(targetType)) {
			val, err := resolve(item)
			if err != nil {
				return zero, false
			}

			b.mu.Lock()
			b.cache[targetType] = val
			b.mu.Unlock()

			return val.(T), true
		}
	}

	return zero, false
}

// MustGet retrieves a dependency from context.
// Panics if not found.
func MustGet[T any](ctx context.Context) T {
	val, ok := Lookup[T](ctx)
	if !ok {
		var zero T
		panic(fmt.Sprintf("bind: no binding found for %T", zero))
	}
	return val
}

// Require retrieves a dependency and returns an error if not found.
//
//	cfg, err := bind.Require[*Config](ctx)
func Require[T any](ctx context.Context) (T, error) {
	val, ok := Lookup[T](ctx)
	if !ok {
		var zero T
		return zero, fmt.Errorf("required dependency not found: %T", zero)
	}
	return val, nil
}

// Inject populates exported struct fields on target with matching bindings.
// Fields with struct tags containing "flag:", "arg:", or "env:" are skipped.
// Returns an error if a provider fails.
//
//	type Server struct {
//	    DB     *sql.DB
//	    Cache  Cache
//	    Port   int `flag:"port"`  // skipped
//	}
//	var s Server
//	if err := bind.Inject(ctx, &s); err != nil {
//	    return err
//	}
func Inject(ctx context.Context, target any) error {
	b, ok := ctx.Value(contextKey{}).(*bindings)
	if !ok || b == nil {
		return nil
	}

	// Build type -> value map, resolving providers.
	byType := make(map[reflect.Type]any, len(b.items))
	for i := range b.items {
		item := &b.items[i]
		key := item.targetType

		if item.provider != nil {
			val, err := resolve(item)
			if err != nil {
				return fmt.Errorf("bind provider for %s: %w", key, err)
			}
			byType[key] = val
			continue
		}

		if key == nil {
			key = reflect.TypeOf(item.value)
		}
		byType[key] = item.value
	}

	v := reflect.ValueOf(target)
	if v.Kind() != reflect.Pointer {
		return nil
	}
	return injectValue(v.Elem(), byType)
}

func resolve(item *binding) (any, error) {
	if item.provider == nil {
		return item.value, nil
	}

	// Singleton: use sync.Once.
	if item.once != nil {
		item.once.Do(func() {
			item.cached, item.cachedErr = item.provider()
		})
		return item.cached, item.cachedErr
	}

	// Regular provider: call each time.
	return item.provider()
}

func injectValue(v reflect.Value, byType map[reflect.Type]any) error {
	if v.Kind() != reflect.Struct {
		return nil
	}

	t := v.Type()
	for i := range t.NumField() {
		field := t.Field(i)

		// Recurse into embedded structs (even if the embedding field is unexported,
		// its exported fields are still accessible).
		if field.Anonymous && field.Type.Kind() == reflect.Struct {
			if err := injectValue(v.Field(i), byType); err != nil {
				return err
			}
			continue
		}

		// Skip unexported fields.
		if !field.IsExported() {
			continue
		}

		// Skip fields with CLI tags.
		if hasCliTag(field) {
			continue
		}

		// Try to find a matching binding.
		val, found := findBinding(field.Type, byType)
		if !found {
			continue
		}

		fv := v.Field(i)
		fv.Set(reflect.ValueOf(val))
	}
	return nil
}

func hasCliTag(field reflect.StructField) bool {
	_, hasFlag := field.Tag.Lookup("flag")
	_, hasArg := field.Tag.Lookup("arg")
	_, hasEnv := field.Tag.Lookup("env")
	return hasFlag || hasArg || hasEnv
}

func findBinding(target reflect.Type, byType map[reflect.Type]any) (any, bool) {
	// Exact type match.
	if val, ok := byType[target]; ok {
		return val, true
	}

	// Interface matching.
	if target.Kind() == reflect.Interface {
		for _, val := range byType {
			if reflect.TypeOf(val).Implements(target) {
				return val, true
			}
		}
	}

	return nil, false
}
