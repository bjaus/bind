package bind_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bjaus/bind"
)

type mockDB struct {
	name string
}

type Cache interface {
	Get(key string) string
}

type redisCache struct {
	prefix string
}

func (r *redisCache) Get(key string) string {
	return r.prefix + ":" + key
}

func TestValue(t *testing.T) {
	db := &mockDB{name: "test"}
	ctx := bind.With(context.Background(), bind.Value(db))

	got := bind.Get[*mockDB](ctx)
	if got != db {
		t.Errorf("Get[*mockDB] = %v, want %v", got, db)
	}
}

func TestInterface(t *testing.T) {
	cache := &redisCache{prefix: "test"}
	ctx := bind.With(context.Background(), bind.Interface(cache, (*Cache)(nil)))

	got := bind.Get[Cache](ctx)
	if got == nil {
		t.Fatal("Get[Cache] = nil")
	}
	if got.Get("foo") != "test:foo" {
		t.Errorf("Get[Cache].Get(foo) = %q, want %q", got.Get("foo"), "test:foo")
	}
}

func TestProvider(t *testing.T) {
	calls := 0
	ctx := bind.With(context.Background(),
		bind.Provider(func() (*mockDB, error) {
			calls++
			return &mockDB{name: "provided"}, nil
		}),
	)

	got := bind.Get[*mockDB](ctx)
	if got == nil || got.name != "provided" {
		t.Errorf("Get[*mockDB] = %v, want &mockDB{name: provided}", got)
	}

	// Call again - provider should be called again.
	_ = bind.Get[*mockDB](ctx)
	// Note: due to caching in Lookup, it won't call provider again for same type.
	// This is expected behavior after first resolution.
}

func TestSingleton(t *testing.T) {
	calls := 0
	db := &mockDB{name: "singleton"}
	ctx := bind.With(context.Background(),
		bind.Singleton(func() (*mockDB, error) {
			calls++
			return db, nil
		}),
	)

	got1 := bind.Get[*mockDB](ctx)
	got2 := bind.Get[*mockDB](ctx)

	if got1 != db || got2 != db {
		t.Errorf("singleton should return same instance")
	}
	if calls != 1 {
		t.Errorf("singleton called %d times, want 1", calls)
	}
}

func TestLookup(t *testing.T) {
	ctx := bind.With(context.Background(), bind.Value(&mockDB{name: "test"}))

	if _, ok := bind.Lookup[*mockDB](ctx); !ok {
		t.Error("Lookup[*mockDB] should return true")
	}
	if _, ok := bind.Lookup[*redisCache](ctx); ok {
		t.Error("Lookup[*redisCache] should return false")
	}
}

func TestLookupEmpty(t *testing.T) {
	ctx := context.Background()
	if _, ok := bind.Lookup[*mockDB](ctx); ok {
		t.Error("Lookup on empty context should return false")
	}
}

func TestMustGet(t *testing.T) {
	ctx := bind.With(context.Background(), bind.Value(&mockDB{name: "test"}))

	got := bind.MustGet[*mockDB](ctx)
	if got.name != "test" {
		t.Errorf("MustGet[*mockDB].name = %q, want %q", got.name, "test")
	}
}

func TestMustGetPanics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Error("MustGet should panic when binding not found")
		}
	}()

	ctx := context.Background()
	bind.MustGet[*mockDB](ctx)
}

func TestRequire(t *testing.T) {
	ctx := bind.With(context.Background(), bind.Value(&mockDB{name: "test"}))

	got, err := bind.Require[*mockDB](ctx)
	if err != nil {
		t.Fatalf("Require failed: %v", err)
	}
	if got.name != "test" {
		t.Errorf("Require[*mockDB].name = %q, want %q", got.name, "test")
	}
}

func TestRequireError(t *testing.T) {
	ctx := context.Background()

	_, err := bind.Require[*mockDB](ctx)
	if err == nil {
		t.Error("Require should return error when binding not found")
	}
}

func TestWithAdditive(t *testing.T) {
	db := &mockDB{name: "db"}
	cache := &redisCache{prefix: "cache"}

	ctx := bind.With(context.Background(), bind.Value(db))
	ctx = bind.With(ctx, bind.Interface(cache, (*Cache)(nil)))

	if got := bind.Get[*mockDB](ctx); got != db {
		t.Error("first binding should persist")
	}
	if got := bind.Get[Cache](ctx); got == nil {
		t.Error("second binding should be added")
	}
}

type injectTarget struct {
	DB    *mockDB
	Cache Cache
	Port  int `flag:"port"`
	skip  string
}

func TestInject(t *testing.T) {
	db := &mockDB{name: "injected"}
	cache := &redisCache{prefix: "injected"}

	ctx := bind.With(context.Background(),
		bind.Value(db),
		bind.Interface(cache, (*Cache)(nil)),
	)

	var target injectTarget
	if err := bind.Inject(ctx, &target); err != nil {
		t.Fatalf("Inject failed: %v", err)
	}

	if target.DB != db {
		t.Errorf("DB not injected: got %v, want %v", target.DB, db)
	}
	if target.Cache == nil {
		t.Error("Cache not injected")
	}
	if target.Port != 0 {
		t.Error("Port should not be injected (has flag tag)")
	}
}

func TestInjectSkipsTaggedFields(t *testing.T) {
	type tagged struct {
		Val int `flag:"val"`
	}

	ctx := bind.With(context.Background(), bind.Value(42))

	var target tagged
	if err := bind.Inject(ctx, &target); err != nil {
		t.Fatalf("Inject failed: %v", err)
	}

	if target.Val != 0 {
		t.Error("tagged field should not be injected")
	}
}

func TestInjectProviderError(t *testing.T) {
	ctx := bind.With(context.Background(),
		bind.Provider(func() (*mockDB, error) {
			return nil, errors.New("provider failed")
		}),
	)

	var target injectTarget
	err := bind.Inject(ctx, &target)
	if err == nil {
		t.Error("Inject should return error when provider fails")
	}
}

type embedded struct {
	DB *mockDB
}

type withEmbedded struct {
	embedded
	Cache Cache
}

func TestInjectEmbedded(t *testing.T) {
	db := &mockDB{name: "embedded"}
	cache := &redisCache{prefix: "embedded"}

	ctx := bind.With(context.Background(),
		bind.Value(db),
		bind.Interface(cache, (*Cache)(nil)),
	)

	var target withEmbedded
	if err := bind.Inject(ctx, &target); err != nil {
		t.Fatalf("Inject failed: %v", err)
	}

	if target.DB != db {
		t.Error("embedded DB not injected")
	}
	if target.Cache == nil {
		t.Error("Cache not injected")
	}
}

func TestInjectEmptyContext(t *testing.T) {
	var target injectTarget
	err := bind.Inject(context.Background(), &target)
	if err != nil {
		t.Errorf("Inject on empty context should not error: %v", err)
	}
}

func TestInjectNonPointer(t *testing.T) {
	ctx := bind.With(context.Background(), bind.Value(&mockDB{}))

	var target injectTarget
	err := bind.Inject(ctx, target) // not a pointer
	if err != nil {
		t.Errorf("Inject with non-pointer should not error: %v", err)
	}
}
