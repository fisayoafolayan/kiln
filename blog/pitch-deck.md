# kiln - Pitch Deck

---

## Slide 1: The Problem

Every Go backend team writes the same code over and over.

For every database table, you write:
- Request/response structs
- Validation logic
- CRUD handlers
- Route wiring
- OpenAPI spec
- Pagination, filtering, sorting

Then the schema changes - and you do it all again.

The API drifts from the database. Tests pass. CI is green. Production breaks.

This is **schema drift**.

---

## Slide 2: The Cost

Schema drift is not a one-time problem. It compounds.

- A renamed column breaks a handler nobody updated
- A new constraint isn't reflected in validation
- The OpenAPI spec lies about what the API actually accepts
- New team members copy stale patterns from existing handlers

Teams spend **hours per week** on structural API code that could be derived directly from the database schema.

---

## Slide 3: The Solution

**kiln** compiles your database schema into a complete Go HTTP API.

```
DB Schema ──► kiln generate ──► Generated Go API ──► Running server
```

One command. Models, validation, handlers, routing, OpenAPI - all generated from the schema. All kept in sync on every regeneration.

---

## Slide 4: How It Works

Write a database schema:

```sql
CREATE TABLE users (
  id    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  email VARCHAR(255) NOT NULL UNIQUE,
  name  VARCHAR(100) NOT NULL,
  role  TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('member', 'admin'))
);
```

Run `kiln generate`. Get:

```
GET    /api/v1/users           List (paginated, filterable, sortable)
POST   /api/v1/users           Create (validated)
GET    /api/v1/users/{id}      Get
PATCH  /api/v1/users/{id}      Update (partial)
DELETE /api/v1/users/{id}      Delete
```

Plus type-safe store, request validation, OpenAPI spec, and a runnable server.

---

## Slide 5: Schema Intelligence

kiln reads more from your schema than you'd expect.

| Schema feature | What kiln generates |
|---|---|
| `CHECK (role IN ('member', 'admin'))` | Enum validation |
| `VARCHAR(255)` | Max-length validation |
| `deleted_at TIMESTAMPTZ` (nullable) | Soft delete behavior |
| Foreign key `posts.user_id → users.id` | Nested route `GET /users/{id}/posts` |
| Junction table with composite PK + 2 FKs | M2M link/unlink endpoints |
| `UNIQUE` constraint | 409 Conflict on duplicate |

No configuration needed. kiln detects these from the schema automatically.

---

## Slide 6: Safe Regeneration

Most generators are one-shot. kiln is designed for continuous regeneration.

Every auto-generated file has an embedded SHA-256 checksum. On regeneration:

- **Untouched files** are overwritten with the new version
- **Edited files** are skipped with a warning
- **Write-once files** (mappers, helpers, main.go) are never touched

```
⚠ SKIPPED  generated/store/users.go (user-modified)
✓ generated/models/users.go
✓ generated/handlers/users.go
✓ docs/openapi.yaml
```

Preview before regenerating with `kiln diff`. No surprises.

---

## Slide 7: Adopt What You Need

Every layer is optional. Teams choose what to generate.

```yaml
generate:
  models: true      # request/response structs
  store: true       # type-safe DB operations
  handlers: false   # write your own
  router: false     # wire routes yourself
  openapi: true     # always in sync
```

Most teams generate models, store, and OpenAPI. Handlers are optional - they're the layer closest to business logic and the first thing you'll outgrow on complex tables.

Per-table control:

```yaml
overrides:
  payments:
    disable: [create, update, delete]   # kiln generates list/get, you handle mutations
```

---

## Slide 8: No Lock-In

There is no runtime dependency on kiln.

The generated code is plain Go. It uses bob (a query builder) for database access - not an ORM, not a framework.

Delete kiln from your system. The code still compiles. The server still runs.

You own the output.

---

## Slide 9: Target Users

**Perfect for:**
- Internal tools and admin APIs
- CRUD-heavy SaaS backends
- B2B APIs where the schema drives the domain
- Rapid prototyping with real database schemas

**Not for:**
- Heavy domain logic (payments, approval workflows, state machines)
- Event-driven architectures
- APIs where endpoints don't map to tables

kiln generates the structural API layer. Business logic is yours.

---

## Slide 10: Where kiln Fits

| | sqlc | ent | kiln |
|---|------|-----|------|
| Input | Hand-written SQL | Go schema DSL | Database schema |
| Output | Types + query functions | Runtime ORM | Types + store + handlers + router + OpenAPI |
| You write | SQL + handlers + router | Schema + handlers | kiln.yaml |
| Runtime dependency | None | ent runtime | bob (query builder) |
| Lock-in | None | ent runtime | None |

sqlc gives you a database layer. kiln gives you a running API.

---

## Slide 11: What a Mature Project Looks Like

After months of use, a typical kiln project:

- **Generated store and models** for every table
- **Generated handlers** for simple CRUD tables (tags, categories, settings)
- **Custom handlers** for tables with business logic (payments, orders)
- **OpenAPI spec** always in sync, generated for all tables
- **Write-once mappers** customized with computed fields and transformations

```go
// Custom handler calling kiln's generated store
func (h *PaymentHandler) Charge(w http.ResponseWriter, r *http.Request) {
    // your business logic
    if err := h.billing.Authorize(r.Context(), req.Amount); err != nil {
        http.Error(w, "payment declined", 422)
        return
    }
    // kiln's generated store
    payment, err := h.store.Create(r.Context(), req)
    ...
}
```

---

## Slide 12: Technical Foundation

- **Database support:** Postgres, MySQL/MariaDB, SQLite
- **Routers:** stdlib `net/http`, Chi (Gin planned)
- **Auth:** JWT and API key middleware scaffolding
- **Validation:** go-playground/validator, auto-wired
- **Error handling:** Database error codes (not string matching), locale-independent
- **Query builder:** bob (lightweight, type-safe, actively maintained)
- **License:** MIT

---

## Slide 13: Shipped Features

- Full CRUD handler generation
- OpenAPI 3.0 spec generation
- FK-derived nested routes
- Many-to-many link/unlink endpoints via junction tables
- Enum validation from CHECK constraints
- Soft deletes from nullable `deleted_at`
- MaxLength from `VARCHAR(N)`
- Filtering, sorting, and pagination
- Checksum-based regeneration safety
- Brownfield adoption (toggle individual layers)
- Bob plugin mode (integrate into existing bob pipelines)
- `kiln doctor` diagnostic command
- `kiln diff` preview command

---

## Slide 14: Roadmap

**Next:**
- Cursor-based pagination
- Relationship loading (`?include=author`)

**Later:**
- Gin framework support
- Batch create/update/delete
- Test scaffolding
- Multi-tenancy / row-level scoping

---

## Slide 15: The Ask

kiln is open source and MIT licensed.

- **GitHub:** [github.com/fisayoafolayan/kiln](https://github.com/fisayoafolayan/kiln)
- **Docs:** [kiln.fisayoafolayan.com](https://kiln.fisayoafolayan.com)
- **Examples:** [Blog API](https://github.com/fisayoafolayan/demo-blog-api) | [Task Tracker](https://github.com/fisayoafolayan/demo-team-task-tracker)

Try it:

```bash
go install github.com/fisayoafolayan/kiln/cmd/kiln@latest
kiln init
kiln generate
go run cmd/server/main.go
```

Schema in. API out.
