# bind

Lightweight dependency injection for Go using context.

## Install

```bash
go get github.com/bjaus/bind
```

## Usage

### Register values

```go
// Concrete value
ctx = bind.With(ctx, bind.Value(db))

// As interface type
ctx = bind.With(ctx, bind.Interface(redisClient, (*Cache)(nil)))

// Lazy provider (called each time)
ctx = bind.With(ctx, bind.Provider(func() (*sql.DB, error) {
    return sql.Open("postgres", dsn)
}))

// Singleton (called once, cached)
ctx = bind.With(ctx, bind.Singleton(func() (*sql.DB, error) {
    return sql.Open("postgres", dsn)
}))
```

### Retrieve values

```go
// Get returns zero value if not found
db := bind.Get[*sql.DB](ctx)

// Lookup returns (value, ok)
if db, ok := bind.Lookup[*sql.DB](ctx); ok {
    // use db
}

// Require returns error if not found
db, err := bind.Require[*sql.DB](ctx)

// MustGet panics if not found
db := bind.MustGet[*sql.DB](ctx)
```

### Struct injection

```go
type Server struct {
    DB    *sql.DB
    Cache Cache
    Port  int `flag:"port"` // skipped (has struct tag)
}

var s Server
if err := bind.Inject(ctx, &s); err != nil {
    return err
}
// s.DB and s.Cache are now populated
```

Fields with `flag:`, `arg:`, or `env:` struct tags are skipped during injection.

## License

MIT
