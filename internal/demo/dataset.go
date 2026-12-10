// Package demo holds a fictional knowledge graph of the company Acme and the
// code that seeds it into (and removes it from) a lore database. The data
// exists for screenshots, first-run exploration and the public search
// golden set eval/queries.yaml; it has nothing to do with any real company.
//
// Every node the seeder creates carries the tag "demo", which is how
// `lore demo seed` detects an already seeded database and how
// `lore demo reset` finds what to delete.
package demo

import (
	"github.com/VadimKalaskin/lore/internal/domain"
)

// Tag marks every node created by the seeder.
const Tag = "demo"

// DefaultRoot is the fake directory under which demo projects are
// registered (/demo/acme-api, ...). The directories do not have to exist.
const DefaultRoot = "/demo"

// Project is a demo project with its components.
type Project struct {
	Slug          string
	Stack         []string
	DefaultBranch string
	GitRemote     string
	Components    []Component
	// DependsOn lists project slugs or "slug/component" refs.
	DependsOn []string
}

// Component is a component of a demo project; Path is relative to the
// project root.
type Component struct {
	Path      string
	Stack     []string
	DependsOn []string // "slug/component" refs within the dataset
}

// Link is an outgoing edge of an Item. To is the Ref of an earlier item,
// "project:<slug>" or "component:<slug>/<path>".
type Link struct {
	Type domain.EdgeType
	To   string
}

// Item is one knowledge node of the dataset.
type Item struct {
	// Ref is a dataset-local name used by links, supersedes and update_of.
	Ref   string
	Kind  domain.Kind
	Title string
	// Summary is optional; lore derives one from the body when empty.
	Summary string
	Body    string
	// Scope is "" (global), "<slug>" or "<slug>/<component path>".
	Scope string
	// Attrs is the attribute struct of the kind (domain.DecisionAttrs, ...).
	Attrs any
	// DueInDays sets attrs.due of plans and commitments relative to the
	// seeding day, so that the demo always has upcoming and overdue items.
	DueInDays *int
	Tags      []string
	Links     []Link
	// Supersedes is the Ref of an active item this one replaces
	// (lore_supersede); Reason explains why.
	Supersedes string
	Reason     string
	// Draft items go to the review queue through lore_propose with Evidence.
	Draft    bool
	Evidence string
	// UpdateOf turns a draft into an update proposal for an earlier item.
	UpdateOf string
}

func days(n int) *int { return &n }

// Projects returns the demo projects.
func Projects() []Project {
	return []Project{
		{
			Slug: "acme-api", Stack: []string{"go", "postgres"}, DefaultBranch: "main",
			GitRemote: "https://git.example.com/acme/acme-api.git",
			Components: []Component{
				{Path: "services/auth", Stack: []string{"go"}},
				{Path: "services/billing", Stack: []string{"go"}, DependsOn: []string{"acme-api/services/auth"}},
			},
		},
		{
			Slug: "acme-web", Stack: []string{"typescript", "react"}, DefaultBranch: "main",
			GitRemote: "https://git.example.com/acme/acme-web.git", DependsOn: []string{"acme-api"},
		},
		{
			Slug: "acme-mobile", Stack: []string{"flutter", "dart"}, DefaultBranch: "main",
			GitRemote: "https://git.example.com/acme/acme-mobile.git", DependsOn: []string{"acme-api"},
		},
	}
}

// Items returns the knowledge nodes in creation order: every Ref used by a
// link, supersedes or update_of is defined earlier in the list.
func Items() []Item {
	return []Item{
		// ---------------------------------------------------------------
		// Global conventions
		// ---------------------------------------------------------------
		{
			Ref: "conv-commits", Kind: domain.KindConvention, Title: "Write commit messages in Conventional Commits format",
			Body: "Every commit message starts with a type and an optional scope: `type(scope): summary`. " +
				"Types: feat, fix, refactor, perf, test, docs, build, ci, chore. The release tooling builds changelogs from them.",
			Attrs: domain.ConventionAttrs{
				Category: "commit_style", Enforcement: domain.EnforcementMust, Key: "commit.format",
				Rule:         "Write commit messages as type(scope): summary (Conventional Commits)",
				Rationale:    "Release notes and semantic version bumps are generated from commit types.",
				ExamplesGood: []string{"feat(billing): prorate plan upgrades", "fix(auth): reject expired refresh tokens"},
				ExamplesBad:  []string{"fixed stuff", "WIP", "Update main.go"},
			},
		},
		{
			Ref: "conv-branches", Kind: domain.KindConvention, Title: "Name branches type/TICKET-short-description",
			Body: "Branch names start with the change type, then the tracker ticket key and a few kebab-case words. " +
				"CI links the branch to the ticket by its key.",
			Attrs: domain.ConventionAttrs{
				Category: "branching", Enforcement: domain.EnforcementShould, Key: "branch.naming",
				Rule:         "Name branches <type>/<ACME-123>-<short-description>",
				ExamplesGood: []string{"feat/ACME-142-invoice-pdf", "fix/ACME-207-token-refresh-race"},
				ExamplesBad:  []string{"my-branch", "vadim/test"},
			},
		},
		{
			Ref: "conv-secrets", Kind: domain.KindConvention, Title: "Never log secrets, tokens or personal data",
			Body: "Logs, traces and error reports must not contain passwords, API keys, JWTs, card numbers, emails or phone numbers. " +
				"Use the redacting logger fields (`log.Secret`, `log.PII`) when a value must be referenced.",
			Attrs: domain.ConventionAttrs{
				Category: "security", Enforcement: domain.EnforcementMust, Key: "security.logging",
				Rule:      "Never write secrets, tokens or personal data (PII) to logs, traces or error reports",
				Rationale: "Logs are shipped to a third-party vendor and kept for 90 days.",
			},
		},
		{
			Ref: "conv-review", Kind: domain.KindConvention, Title: "Код-ревью: минимум один апрув перед мержем в main",
			Body: "Любой pull request в main мержится только после одобрения хотя бы одного ревьюера, не автора. " +
				"Изменения в миграциях базы и в авторизации требуют двух апрувов. Прямые пуши в main запрещены.",
			Attrs: domain.ConventionAttrs{
				Category: "review", Enforcement: domain.EnforcementMust, Key: "review.approvals",
				Rule: "Мержить в main только после хотя бы одного апрува ревьюера; миграции и авторизация — два апрува",
			},
		},

		// ---------------------------------------------------------------
		// acme-api conventions
		// ---------------------------------------------------------------
		{
			Ref: "conv-errors", Kind: domain.KindConvention, Scope: "acme-api",
			Title: "Wrap errors with context using fmt.Errorf and %w",
			Body: "Return errors instead of panicking, and wrap them with what the function was doing: " +
				"`fmt.Errorf(\"load invoice %s: %w\", id, err)`. Handlers map domain errors to HTTP status codes in one place " +
				"(`httperr.Write`); never compare error strings.",
			Attrs: domain.ConventionAttrs{
				Category: "code_style", Enforcement: domain.EnforcementMust, Key: "go.errors",
				Rule:           "Wrap returned errors with context via fmt.Errorf(\"...: %w\", err); no panics in request paths",
				AppliesToPaths: []string{"**/*.go"},
				ExamplesGood:   []string{`return fmt.Errorf("charge customer %s: %w", id, err)`},
				ExamplesBad:    []string{`panic(err)`, `if err.Error() == "not found"`},
			},
		},
		{
			Ref: "conv-json-case", Kind: domain.KindConvention, Scope: "acme-api",
			Title: "Use snake_case for JSON field names in public API responses",
			Body: "All request and response bodies of the public REST API use snake_case keys. " +
				"Go structs declare explicit json tags; generated OpenAPI schemas are checked in CI.",
			Attrs: domain.ConventionAttrs{
				Category: "api_contract", Enforcement: domain.EnforcementMust, Key: "api.json_case",
				Rule:         "Public API JSON keys are snake_case",
				ExamplesGood: []string{`{"customer_id": "cus_1", "created_at": "2026-01-02T10:00:00Z"}`},
				ExamplesBad:  []string{`{"customerId": "cus_1"}`},
			},
		},
		{
			Ref: "conv-money", Kind: domain.KindConvention, Scope: "acme-api",
			Title: "Store money as integer minor units, never as float",
			Body: "Amounts are int64 counts of the currency's minor unit (cents) plus an ISO 4217 currency code: " +
				"`amount_cents`, `currency`. Floating point is forbidden for money in code, SQL and JSON.",
			Attrs: domain.ConventionAttrs{
				Category: "code_style", Enforcement: domain.EnforcementMust, Key: "billing.money",
				Rule:           "Represent money as int64 minor units (amount_cents) with an ISO 4217 currency; never float64",
				Rationale:      "Rounding errors in invoices are a legal problem, not a cosmetic one.",
				AppliesToPaths: []string{"services/billing/**"},
				ExamplesGood:   []string{"AmountCents int64 `json:\"amount_cents\"`"},
				ExamplesBad:    []string{"Amount float64 `json:\"amount\"`"},
			},
		},
		{
			Ref: "conv-go-tests", Kind: domain.KindConvention, Scope: "acme-api",
			Title: "Cover handlers with table-driven tests and run go test -race in CI",
			Body: "Each HTTP handler gets a table-driven test that covers success, validation errors and authorization. " +
				"Integration tests use testcontainers with a real PostgreSQL; CI runs `go test -race ./...`.",
			Attrs: domain.ConventionAttrs{
				Category: "testing", Enforcement: domain.EnforcementShould, Key: "testing.go",
				Rule: "Table-driven tests for every handler; integration tests against real PostgreSQL; go test -race in CI",
			},
		},

		// ---------------------------------------------------------------
		// acme-web and acme-mobile conventions
		// ---------------------------------------------------------------
		{
			Ref: "conv-web-case", Kind: domain.KindConvention, Scope: "acme-web",
			Title: "Use camelCase in TypeScript and convert API payloads at the client boundary",
			Body: "The generated API client converts snake_case JSON from acme-api to camelCase objects and back. " +
				"Components never see snake_case keys.",
			Attrs: domain.ConventionAttrs{
				Category: "naming", Enforcement: domain.EnforcementShould, Key: "web.case",
				Rule: "camelCase everywhere in TypeScript; convert snake_case payloads only inside src/api",
			},
		},
		{
			Ref: "conv-web-branches", Kind: domain.KindConvention, Scope: "acme-web",
			Title: "Name web branches after the Linear issue: type/WEB-123-slug",
			Body: "The web team tracks work in Linear, not in the ACME tracker, so branch names carry the WEB issue id. " +
				"This overrides the global branch naming rule for acme-web.",
			Attrs: domain.ConventionAttrs{
				Category: "branching", Enforcement: domain.EnforcementShould, Key: "branch.naming",
				Rule:         "Name branches <type>/<WEB-123>-<slug> using the Linear issue id",
				ExamplesGood: []string{"feat/WEB-88-billing-page"},
			},
		},
		{
			Ref: "conv-web-e2e", Kind: domain.KindConvention, Scope: "acme-web",
			Title: "Cover checkout and login flows with Playwright end-to-end tests",
			Body: "Critical user journeys (sign up, login, checkout, plan change) have Playwright specs that run on every pull request " +
				"against a preview deployment.",
			Attrs: domain.ConventionAttrs{
				Category: "testing", Enforcement: domain.EnforcementShould, Key: "testing.e2e",
				Rule: "Every critical user flow has a Playwright e2e spec that runs on pull requests",
			},
		},
		{
			Ref: "conv-mobile-l10n", Kind: domain.KindConvention, Scope: "acme-mobile",
			Title: "Все строки интерфейса — через локализацию ARB, без хардкода",
			Body: "Тексты для пользователя во Flutter-приложении берутся только из файлов локализации `lib/l10n/app_*.arb` " +
				"через `AppLocalizations.of(context)`. Поддерживаем английский и русский; строки в виджетах не хардкодим.",
			Attrs: domain.ConventionAttrs{
				Category: "code_style", Enforcement: domain.EnforcementMust, Key: "mobile.l10n",
				Rule:         "Пользовательские строки только через AppLocalizations и ARB-файлы (en, ru)",
				ExamplesGood: []string{"Text(AppLocalizations.of(context)!.payNow)"},
				ExamplesBad:  []string{"Text('Оплатить')"},
			},
		},

		// ---------------------------------------------------------------
		// Decisions
		// ---------------------------------------------------------------
		{
			Ref: "dec-postgres", Kind: domain.KindDecision, Scope: "acme-api",
			Title: "Use PostgreSQL as the primary database instead of MongoDB",
			Body: "Billing data is relational (customers, subscriptions, invoices, payments) and needs multi-row transactions. " +
				"PostgreSQL 16 with JSONB covers the few schemaless parts.",
			Attrs: domain.DecisionAttrs{
				Context:  "The first prototype stored everything in MongoDB; invoices and payments drifted out of sync after partial failures.",
				Decision: "All services of acme-api store their data in PostgreSQL; schema changes go through goose migrations.",
				Alternatives: []domain.Alternative{
					{Option: "MongoDB", WhyNot: "No convenient multi-document transactions and joins for billing reports"},
					{Option: "MySQL", WhyNot: "Weaker JSONB and partial index support; the team knows PostgreSQL better"},
				},
				Consequences: "One managed PostgreSQL cluster; every schema change needs a reviewed migration; reporting can use SQL directly.",
				DecidedAt:    "2025-03-04",
			},
			Links: []Link{{Type: domain.EdgeAffects, To: "project:acme-api"}},
		},
		{
			Ref: "dec-offset", Kind: domain.KindDecision, Scope: "acme-api",
			Title: "Paginate list endpoints with offset and limit",
			Body:  "List endpoints accept `offset` and `limit` query parameters and return `total`.",
			Attrs: domain.DecisionAttrs{
				Context:      "The first public endpoints needed paging quickly.",
				Decision:     "Use ?offset=&limit= with a total count in every list response.",
				Alternatives: []domain.Alternative{{Option: "No pagination", WhyNot: "Customer lists already exceed 10k rows"}},
				Consequences: "Simple for clients; deep pages get slow.",
				DecidedAt:    "2025-03-20",
			},
		},
		{
			Ref: "dec-cursor", Kind: domain.KindDecision, Scope: "acme-api", Supersedes: "dec-offset",
			Reason: "Offset paging timed out on large tenants and skipped rows during concurrent inserts",
			Title:  "Paginate list endpoints with opaque cursors",
			Body: "List endpoints take `?cursor=&limit=` and return `next_cursor` (null on the last page). " +
				"The cursor is a base64-encoded (sort key, id) pair that clients must treat as opaque. This replaces offset and limit paging; " +
				"total counts are no longer returned.",
			Attrs: domain.DecisionAttrs{
				Context:  "Offset/limit queries on invoices took seconds for large tenants and returned duplicates or skipped rows while new invoices were inserted.",
				Decision: "Keyset pagination with opaque next_cursor tokens for every list endpoint of the public API.",
				Alternatives: []domain.Alternative{
					{Option: "Keep offset/limit", WhyNot: "Deep pages scan and discard rows; results shift under concurrent writes"},
					{Option: "Page numbers with cached totals", WhyNot: "Totals are expensive and stale; same shifting problem"},
				},
				Consequences: "Clients can no longer jump to page N or show exact totals; infinite scroll and incremental sync become cheap.",
				DecidedAt:    "2025-09-12",
			},
			Links: []Link{{Type: domain.EdgeAffects, To: "project:acme-web"}, {Type: domain.EdgeAffects, To: "project:acme-mobile"}},
		},
		{
			Ref: "dec-jwt", Kind: domain.KindDecision, Scope: "acme-api/services/auth",
			Title: "Issue short-lived JWT access tokens with rotating refresh tokens",
			Body: "Access tokens are JWTs valid for 15 minutes. Refresh tokens are opaque, valid for 30 days, stored hashed and rotated on every use; " +
				"reusing an old refresh token revokes the whole token family.",
			Attrs: domain.DecisionAttrs{
				Context:  "Web and mobile clients both need to stay logged in, and a stolen token must stop working quickly.",
				Decision: "15-minute JWT access tokens plus rotating opaque refresh tokens with reuse detection.",
				Alternatives: []domain.Alternative{
					{Option: "Server-side sessions in Redis", WhyNot: "Every request needs a Redis lookup; awkward for the mobile app"},
					{Option: "Long-lived JWTs (30 days)", WhyNot: "Cannot be revoked before expiry"},
				},
				Consequences: "Clients must refresh transparently on 401; logout revokes the refresh token family; auth service keeps a token table.",
				DecidedAt:    "2025-05-28",
			},
			Links: []Link{{Type: domain.EdgeAffects, To: "project:acme-web"}, {Type: domain.EdgeAffects, To: "project:acme-mobile"}},
		},
		{
			Ref: "dec-stripe", Kind: domain.KindDecision, Scope: "acme-api/services/billing",
			Title: "Принимаем платежи через Stripe",
			Body: "Платёжный провайдер — Stripe: карты, SEPA и Apple Pay из коробки, Billing для подписок не используем — " +
				"подписки и счета считает наш сервис billing, Stripe только проводит платежи.",
			Attrs: domain.DecisionAttrs{
				Context:  "Нужен провайдер для карт и SEPA в ЕС и США с нормальным API и вебхуками.",
				Decision: "Stripe PaymentIntents для всех платежей; подписки и инвойсы остаются в нашем сервисе billing.",
				Alternatives: []domain.Alternative{
					{Option: "Adyen", WhyNot: "Дороже на наших объёмах и долгий онбординг"},
					{Option: "PayPal", WhyNot: "Слабый API для рекуррентных платежей"},
				},
				Consequences: "Обрабатываем вебхуки Stripe идемпотентно; ключи Stripe живут только в сервисе billing.",
				DecidedAt:    "2025-04-15",
			},
		},
		{
			Ref: "dec-outbox", Kind: domain.KindDecision, Scope: "acme-api/services/billing",
			Title: "Publish billing events through a transactional outbox",
			Body: "Billing writes domain events (invoice.paid, subscription.cancelled) to an outbox table in the same transaction as the change; " +
				"a relay publishes them to NATS and marks them sent.",
			Attrs: domain.DecisionAttrs{
				Context:  "Events published directly after commit were lost when the process crashed between the commit and the publish.",
				Decision: "Transactional outbox table plus a relay worker with at-least-once delivery.",
				Alternatives: []domain.Alternative{
					{Option: "Publish after commit", WhyNot: "Loses events on crashes"},
					{Option: "Change data capture with Debezium", WhyNot: "Too much infrastructure for one service"},
				},
				Consequences: "Consumers must be idempotent; the outbox table is pruned daily.",
				DecidedAt:    "2025-10-02",
			},
		},
		{
			Ref: "dec-react-query", Kind: domain.KindDecision, Scope: "acme-web",
			Title: "Manage server state with TanStack Query instead of Redux",
			Body: "Data fetched from acme-api lives in the TanStack Query (React Query) cache; Redux is removed. " +
				"Local UI state stays in component state or Zustand.",
			Attrs: domain.DecisionAttrs{
				Context:  "Most Redux code in acme-web was hand-written caching of API responses with stale data bugs.",
				Decision: "TanStack Query for all server state, with infinite queries for cursor-paginated lists.",
				Alternatives: []domain.Alternative{
					{Option: "Redux Toolkit with RTK Query", WhyNot: "Keeps the Redux store we want to delete"},
					{Option: "SWR", WhyNot: "Weaker mutation and infinite-query support"},
				},
				Consequences: "Cache invalidation is declared per mutation; the Redux DevTools workflow goes away.",
				DecidedAt:    "2025-06-10",
			},
		},
		{
			Ref: "dec-riverpod", Kind: domain.KindDecision, Scope: "acme-mobile",
			Title: "Use Riverpod for state management in the Flutter app",
			Body:  "acme-mobile uses Riverpod 2 providers with code generation for state and dependency injection.",
			Attrs: domain.DecisionAttrs{
				Context:  "The app mixed setState, Provider and singletons; testing screens required global mocks.",
				Decision: "Riverpod (with riverpod_generator) for all app state and DI.",
				Alternatives: []domain.Alternative{
					{Option: "Bloc", WhyNot: "Verbose for the many small screens of the app"},
					{Option: "Provider", WhyNot: "Its author recommends Riverpod; no compile-time safety"},
				},
				Consequences: "Widgets are ConsumerWidgets; providers are overridden in widget tests instead of global mocks.",
				DecidedAt:    "2025-07-01",
			},
		},
		{
			Ref: "dec-argocd", Kind: domain.KindDecision,
			Title: "Deploy all services to Kubernetes with Argo CD (GitOps)",
			Body: "Every Acme service ships as a container to the shared Kubernetes cluster. Desired state lives in the acme-deploy repository " +
				"and Argo CD syncs it; nobody runs kubectl apply by hand.",
			Attrs: domain.DecisionAttrs{
				Context:  "Manual deploys from laptops caused config drift between staging and production.",
				Decision: "GitOps with Argo CD: merging to acme-deploy is the only way to change a running environment.",
				Alternatives: []domain.Alternative{
					{Option: "Heroku", WhyNot: "Cost at our scale and no private networking to the database"},
					{Option: "docker-compose on VMs", WhyNot: "No rolling deploys or autoscaling"},
				},
				Consequences: "Rollbacks are git reverts; secrets come from External Secrets, not from manifests.",
				DecidedAt:    "2025-02-18",
			},
		},

		// ---------------------------------------------------------------
		// Plans
		// ---------------------------------------------------------------
		{
			Ref: "plan-cursor", Kind: domain.KindPlan, Scope: "acme-api", DueInDays: days(21),
			Title: "Migrate all list endpoints to cursor pagination",
			Body:  "Roll out the cursor pagination decision endpoint by endpoint, keeping clients informed in #api-changes.",
			Attrs: domain.PlanAttrs{
				Goal:       "Every list endpoint of the public API uses next_cursor; offset/limit is gone.",
				PlanStatus: "active",
				Steps: []domain.PlanStep{
					{Text: "GET /v1/invoices", Done: true},
					{Text: "GET /v1/customers", Done: true},
					{Text: "GET /v1/subscriptions"},
					{Text: "GET /v1/webhook-deliveries"},
					{Text: "Remove offset support from the shared pagination package"},
				},
			},
			Links: []Link{{Type: domain.EdgeRelatesTo, To: "dec-cursor"}},
		},
		{
			Ref: "plan-offline", Kind: domain.KindPlan, Scope: "acme-mobile", DueInDays: days(60),
			Title: "Offline mode for the mobile app",
			Body:  "Let field users browse invoices and customers without a connection and sync changes when back online.",
			Attrs: domain.PlanAttrs{
				Goal:       "Read-only offline access to recent invoices and customers, then queued edits.",
				PlanStatus: "idea",
				Steps: []domain.PlanStep{
					{Text: "Local cache with drift (SQLite)"},
					{Text: "Incremental sync using next_cursor"},
					{Text: "Queue offline edits and resolve conflicts"},
				},
			},
			Links: []Link{{Type: domain.EdgeDependsOn, To: "plan-cursor"}},
		},

		// ---------------------------------------------------------------
		// Changes
		// ---------------------------------------------------------------
		{
			Ref: "chg-invoices-cursor", Kind: domain.KindChange, Scope: "acme-api",
			Title: "Remove offset and limit parameters from GET /v1/invoices",
			Body: "GET /v1/invoices ignores `offset` and no longer returns `total`. Clients must pass `cursor` from the previous " +
				"response's `next_cursor`. Released in API 2025.10; acme-web and acme-mobile must update their invoice lists.",
			Attrs: domain.ChangeAttrs{
				ChangeType: "api_contract", Breaking: true,
				Affected: []string{"GET /v1/invoices", "acme-web invoice table", "acme-mobile invoices screen"},
			},
			Links: []Link{
				{Type: domain.EdgeImplements, To: "dec-cursor"},
				{Type: domain.EdgeImplements, To: "plan-cursor"},
				{Type: domain.EdgeAffects, To: "project:acme-web"},
				{Type: domain.EdgeAffects, To: "project:acme-mobile"},
			},
		},
		{
			Ref: "chg-amount-cents", Kind: domain.KindChange, Scope: "acme-api/services/billing",
			Title: "Add amount_cents and currency columns to the invoices table",
			Body: "Migration 0042 adds `amount_cents bigint` and `currency char(3)` to invoices and backfills them from the old " +
				"numeric `amount`. The old column stays read-only until all readers have moved.",
			Attrs: domain.ChangeAttrs{ChangeType: "schema", Affected: []string{"invoices table", "migration 0042"}},
			Links: []Link{{Type: domain.EdgeRelatesTo, To: "conv-money"}},
		},
		{
			Ref: "chg-refresh-rotation", Kind: domain.KindChange, Scope: "acme-api/services/auth",
			Title: "Refresh tokens are rotated on every use",
			Body: "POST /v1/auth/refresh now returns a new refresh token each time and invalidates the old one. " +
				"Clients must store the new token atomically; two parallel refreshes with the same token log the user out.",
			Attrs: domain.ChangeAttrs{ChangeType: "behavior", Affected: []string{"POST /v1/auth/refresh"}},
			Links: []Link{
				{Type: domain.EdgeImplements, To: "dec-jwt"},
				{Type: domain.EdgeAffects, To: "project:acme-mobile"},
				{Type: domain.EdgeAffects, To: "project:acme-web"},
			},
		},

		// ---------------------------------------------------------------
		// Notes
		// ---------------------------------------------------------------
		{
			Ref: "note-webhooks", Kind: domain.KindNote, Scope: "acme-api/services/billing",
			Title: "Stripe webhooks arrive out of order and more than once",
			Body: "Stripe retries webhooks for up to three days and does not guarantee ordering. Deduplicate by `event.id` in the " +
				"processed_events table and compare `created` before applying a state change, or a late `invoice.payment_failed` " +
				"can overwrite a newer `invoice.paid`.",
			Attrs: domain.NoteAttrs{NoteType: "gotcha"},
			Links: []Link{{Type: domain.EdgeRelatesTo, To: "dec-stripe"}},
		},
		{
			Ref: "note-local-dev", Kind: domain.KindNote, Scope: "acme-api",
			Title: "Run the API locally with docker compose",
			Body: "`make dev` starts PostgreSQL, NATS and a Stripe CLI webhook forwarder with docker compose; `make migrate seed` " +
				"applies migrations and loads fixtures; the API listens on localhost:8080.",
			Attrs: domain.NoteAttrs{NoteType: "howto"},
		},
		{
			Ref: "note-api-client", Kind: domain.KindNote, Scope: "acme-web",
			Title: "Regenerate the TypeScript API client from the OpenAPI spec",
			Body: "After acme-api changes its contract, run `npm run api:generate`; it downloads openapi.yaml from the staging API " +
				"and rewrites src/api/generated. Commit the generated files together with the code that uses them.",
			Attrs: domain.NoteAttrs{NoteType: "howto"},
		},
		{
			Ref: "note-ios-push", Kind: domain.KindNote, Scope: "acme-mobile",
			Title: "iOS-симулятор не получает push-уведомления от APNs",
			Body: "На симуляторе iOS реальные push-уведомления через APNs не приходят. Проверяйте пуши на физическом устройстве " +
				"или кидайте тестовый payload через `xcrun simctl push`.",
			Attrs: domain.NoteAttrs{NoteType: "gotcha"},
		},
		{
			Ref: "note-clock-skew", Kind: domain.KindNote, Scope: "acme-mobile",
			Title: "Android devices with a wrong clock reject fresh access tokens",
			Body: "Some Android phones run minutes off; validating `nbf`/`iat` locally then fails and the app loops on refresh. " +
				"Do not validate token times on the device; rely on the API's 401 and allow 60 s leeway on the server.",
			Attrs: domain.NoteAttrs{NoteType: "gotcha"},
			Links: []Link{{Type: domain.EdgeRelatesTo, To: "dec-jwt"}},
		},

		// ---------------------------------------------------------------
		// Terms
		// ---------------------------------------------------------------
		{
			Ref: "term-tenant", Kind: domain.KindTerm, Title: "Tenant",
			Body: "An Acme customer account (a company) with its own users, data and billing. Every table has a tenant_id and every " +
				"query is scoped by it.",
			Attrs: domain.TermAttrs{Aliases: []string{"workspace", "organization", "org"}},
		},
		{
			Ref: "term-mrr", Kind: domain.KindTerm, Scope: "acme-api/services/billing", Title: "MRR",
			Body:  "Monthly recurring revenue: the sum of all active subscription prices normalized to one month, excluding one-off charges.",
			Attrs: domain.TermAttrs{Aliases: []string{"monthly recurring revenue"}},
		},
		{
			Ref: "term-dunning", Kind: domain.KindTerm, Scope: "acme-api/services/billing", Title: "Dunning",
			Body: "The retry schedule after a failed subscription payment: retries on days 1, 3 and 7 with reminder emails, then the " +
				"subscription is cancelled. По-русски — повторные списания.",
			Attrs: domain.TermAttrs{Aliases: []string{"payment retries", "повторные списания"}},
			Links: []Link{{Type: domain.EdgeRelatesTo, To: "note-webhooks"}},
		},

		// ---------------------------------------------------------------
		// Commitments
		// ---------------------------------------------------------------
		{
			Ref: "promise-guide", Kind: domain.KindCommitment, Scope: "acme-api", DueInDays: days(3),
			Title: "Send the cursor pagination migration guide to the web team",
			Body:  "Maria asked for a short guide with request/response examples before they rewrite the invoice table.",
			Attrs: domain.CommitmentAttrs{Direction: domain.DirectionIOwe, Counterparty: "Maria Chen", Origin: "chat"},
			Links: []Link{{Type: domain.EdgeRelatesTo, To: "chg-invoices-cursor"}},
		},
		{
			Ref: "promise-security-review", Kind: domain.KindCommitment, Scope: "acme-api", DueInDays: days(-2),
			Title: "Security review of refresh token rotation",
			Body:  "Dmitri promised to review the token family revocation logic before the mobile release.",
			Attrs: domain.CommitmentAttrs{Direction: domain.DirectionOwedToMe, Counterparty: "Dmitri Volkov", Origin: "call"},
			Links: []Link{{Type: domain.EdgeRelatesTo, To: "chg-refresh-rotation"}},
		},
		{
			Ref: "promise-audit-export", Kind: domain.KindCommitment, DueInDays: days(10),
			Title: "Export failed Stripe payouts for the quarterly audit",
			Body:  "Finance needs a CSV of failed payouts and refunds for the quarter.",
			Attrs: domain.CommitmentAttrs{Direction: domain.DirectionIOwe, Counterparty: "Finance team", Origin: "manual"},
		},

		// ---------------------------------------------------------------
		// Drafts in the review queue
		// ---------------------------------------------------------------
		{
			Ref: "draft-timestamps", Kind: domain.KindConvention, Scope: "acme-api", Draft: true,
			Title: "Return timestamps as RFC 3339 strings in UTC",
			Body:  "API payloads must not use unix seconds or local times; every timestamp is an RFC 3339 string with a Z suffix.",
			Attrs: domain.ConventionAttrs{
				Category: "api_contract", Enforcement: domain.EnforcementMust, Key: "api.timestamps",
				Rule: "Timestamps in API payloads are RFC 3339 strings in UTC (2026-01-02T10:00:00Z)",
			},
			Evidence: "User in session: \"from now on every timestamp in API responses is RFC 3339 in UTC, no unix seconds anywhere\"",
		},
		{
			Ref: "draft-xcode", Kind: domain.KindNote, Scope: "acme-mobile", Draft: true,
			Title: "iOS build fails after an Xcode upgrade until CocoaPods is updated",
			Body:  "After upgrading Xcode, `flutter build ios` fails in pod install; run `sudo gem install cocoapods` and `pod repo update`.",
			Attrs: domain.NoteAttrs{NoteType: "gotcha"},
			Evidence: "Build log: \"CocoaPods could not find compatible versions for pod Firebase/Messaging\"; fixed after " +
				"updating CocoaPods to the latest release",
		},
		{
			Ref: "draft-commits-breaking", Kind: domain.KindConvention, Draft: true, UpdateOf: "conv-commits",
			Title: "Write commit messages in Conventional Commits format",
			Body: "Every commit message starts with a type and an optional scope: `type(scope): summary`. " +
				"Breaking changes add `!` after the type and a `BREAKING CHANGE:` footer.",
			Attrs: domain.ConventionAttrs{
				Category: "commit_style", Enforcement: domain.EnforcementMust, Key: "commit.format",
				Rule:         "Write commit messages as type(scope): summary; mark breaking changes with ! and a BREAKING CHANGE footer",
				ExamplesGood: []string{"feat(api)!: remove offset pagination from /v1/invoices"},
			},
			Evidence: "Review comment on PR #412: \"please mark breaking API changes with feat!: so the release bot bumps the major version\"",
		},
	}
}
