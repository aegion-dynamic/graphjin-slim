# openapi

OpenAPI 3.0 specification generator for GraphJin services. Saved named
queries become REST paths; discovered tables become reusable schema
components.

The generator is pure: it consumes a plain snapshot produced by the engine
(`core.OpenAPIInputs`) and renders a document. It depends only on public
compiler packages (`qcode`, `sdata`, `schema`, `graph`, `allow`) — no engine
internals, no database access, no network.

## Usage

```go
import "github.com/aegion-dynamic/graphjin-slim/openapi/v3"

gjs, err := serv.NewGraphJinService(conf,
    serv.OptionSetModule(openapi.Module(openapi.Config{Title: "My API"})),
)
```

This serves an OpenAPI document at `/api/v1/openapi.json`. For custom
routers, `HttpService.ModuleRoutes()` exposes every mounted module's routes.

Variables are supplied explicitly on every call — GET query parameters
or a flat POST body. A missing variable is an error naming it; nothing
is silently filled. The stored `<name>.json` file documents an example
invocation, is version-controlled with the query, and pre-fills the
console editor, but never substitutes for request values.

Setting `modules.openapi.specs_dir` in the service config writes the spec to
disk at mount time (as `openapi.json`, or `<ns>.openapi.json` for namespaced
services) for SDK codegen pipelines. Failures are logged and do not block
startup.

## Behavior

- Queries that fail to compile are skipped.
- In production-security mode the allow list is the complete set of
  executable queries, so generated specs never expose more than production
  allows.
- HTTP methods map from operation type: queries get GET+POST; inserts POST;
  updates/upserts PUT+POST; deletes DELETE+POST.
- With multiple databases attached, non-default databases' tables are
  prefixed in component names to avoid collisions.
- Table columns are required properties. A nullable SQL column is
  `nullable`, so generated clients type it as `T | null`.
- An enum column is a string union of its labels. Labels come from
  database discovery and are kept in the schema file with `@enum`.
- A JSON column is the object its schema declares (a json table, or the
  table the column points at). With no declared shape it is a free-form
  object. A JSON variable stays an unconstrained JSON value.

## API

- `Generate(inputs core.OpenAPIInputs, cfg Config) (*Document, error)` — pure
  rendering from a snapshot.
- `GenerateJSON(gj *core.GraphJin, ns *string, cfg Config) (json.RawMessage, error)`
  — collects inputs from the engine and renders indented JSON.
- `Module(cfg Config)` — returns a service module for `serv.OptionSetModule`;
  reads its settings from the `modules.openapi:` config section.
