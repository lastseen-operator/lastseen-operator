# Writing a provider

A provider answers one question for lastseen-operator: **was this credential used in this time window, and how sure are you?** This page walks you through writing one. It uses the fake provider in `internal/provider/fake` as the worked example. No real service code exists yet.

You do not need to know Kubernetes internals. You need Go and a way to read usage records from the service you want to support.

## 0. Before you write code

1. Open a "provider request" issue and describe what usage records the service exposes, how long it keeps them, and how late they appear.
2. A new provider type changes the API (ProviderConfig has a fixed list of types), so it needs an architecture decision record (see `docs/adr/README.md`). Wait for that to be accepted.
3. Plan a **read-only** credential for the service. If the service cannot give a read-only credential for usage records, say so in the issue.

## 1. Learn the contract (10 minutes)

Read these three files in `internal/provider`:

- `provider.go`: the `EvidenceProvider` interface and the `Evidence` type.
- `errors.go`: the error kinds.
- `fake/fake.go`: a complete working provider.

The rules that matter most:

| Rule | Why |
|---|---|
| Never change anything at the service. | The operator is advisory only (docs/adr/001). |
| On any error, return zero `Evidence`. | An error must never look like an answer. |
| `NotUsed` counts as proof only with `Full` coverage. | Silence from an incomplete record proves nothing. |
| Use the request's `Now`, never the wall clock. | Results must be repeatable in tests. |
| Never put a secret in an error, a log line or `Evidence`. | The zero-secret rule (docs/adr/005). |
| Report the window you can really answer for: it ends at `Now` minus `MaxLag`. | Records arrive late. |

## 2. Make a package

Create `internal/provider/<name>/` with `<name>.go` and `<name>_test.go`. Copy `fake/fake.go` as a starting point and delete the scenario code you do not need.

## 3. Write `Observe` in this order

```go
func (p *Provider) Observe(ctx context.Context, req provider.ObservationRequest) (provider.Evidence, error) {
	// 1. Stop early if the caller gave up.
	if err := ctx.Err(); err != nil {
		return provider.Evidence{}, p.fail("observe", provider.ErrTransient, err, 0)
	}
	// 2. Reject bad requests before touching the network.
	if err := req.Validate(); err != nil {
		return provider.Evidence{}, p.fail("observe", provider.ErrInvalidRequest, err, 0)
	}
	// 3. Refuse kinds you cannot answer, and windows longer than your retention.
	// 4. Ask the service. Pass ctx to every network call.
	// 5. Translate every failure into one of the error kinds (table below).
	// 6. Build the Evidence window: end = req.Now - MaxLag, start = end - req.Window.
	// 7. Set Coverage to Full only when the records are complete for the whole window.
	// 8. Return the Evidence. Set ObservedAt to req.Now.
	return provider.Evidence{}, nil
}
```

Translate failures like this:

| What the service says | Error kind |
|---|---|
| 401 or 403, "access denied" | `ErrUnauthorized` |
| 429 or "slow down" (set `RetryAfter`) | `ErrRateLimited` |
| 5xx, timeouts, connection reset | `ErrTransient` |
| "this credential does not exist" | `ErrNotFound` |
| the log endpoint is missing, or the feature is off | `ErrUnsupported`, **not** `ErrNotFound` |
| your window is longer than the service keeps records | `ErrRetentionExceeded` |

`ErrNotFound` means only that the service does not know the credential identifier. It never means "no use found".

## 3a. Keep secrets out

- Hold the audit credential in a field of your provider and register it with `redact.Registry.Register`. If `Register` returns an error (too short, too repetitive), refuse to start and report it.
- Build errors with `provider.NewError(kind, name, operation, p.reg.SanitizeError(cause))`. The error text never includes the cause, but the cause is still reachable with `errors.As`, so sanitise it.
- Log through `p.reg.Sanitize`.
- Convert the service's own error types to the kinds above **before** wrapping, because a sanitised error supports `errors.Is` only.

## 4. Write the test fixture

The conformance suite needs to put your provider into ten situations. You do this with a fake backend, for example an `httptest.Server`. Copy the `fixture()` function from `internal/provider/fake/fake_test.go`:

```go
func fixture() conformance.Fixture {
	return conformance.Fixture{
		New: func(s conformance.Scenario) (provider.EvidenceProvider, conformance.Backend) {
			// Start your fake backend in scenario s and return your provider plus a
			// Backend that reports how many state-changing requests it saw and
			// everything your provider logged.
		},
		Canary:     "a-fake-credential-value",
		Credential: provider.CredentialRef{Provider: "yourname", Identifier: "app_user"},
		Now:        time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
	}
}
```

The scenarios are listed in `conformance.AllScenarios()`: healthy, used, unauthorized, transient, rate-limited, unknown-credential, endpoint-missing, hangs, echoes-credential and delayed-records. Your fake backend must be able to produce each one.

## 5. Run the suite

From the repository root:

```bash
go test -race -v ./internal/provider/yourname/
```

Add `conformance.Run(t, fixture())` to a test function. Each check appears as a subtest.

## 6. Read a failure

| Check | What it means | Usual fix |
|---|---|---|
| `capabilities` | `Name` or `Capabilities` is empty, unknown or unstable | Return fixed values |
| `valid-evidence` | The evidence is inconsistent or uses the wrong window or time | Follow the table in section 1 |
| `errors-never-confident-not-used` | An error was returned with evidence, or mapped to the wrong kind | Return zero evidence; re-check the translation table |
| `no-secrets-anywhere` | The canary appeared in an error, log or evidence | Sanitise; never print raw backend text |
| `context-cancellation` | `Observe` kept running after its context ended | Pass `ctx` to every call |
| `deterministic` | Two identical calls gave different results | Use `req.Now`; avoid random or wall-clock values |
| `read-only` | A state-changing request was sent | Remove it. Only read endpoints are allowed. |
| `retention-and-lag` | A window beyond retention, or delayed records, gave a confident NotUsed | Return `ErrRetentionExceeded` or `Partial` coverage |
| `invalid-requests` | A bad request was answered | Call `req.Validate()` first |

## 7. Before you open a pull request

- The conformance suite passes with `go test -race`.
- `make lint` and `make test` pass.
- No real credentials appear anywhere, including test files and logs.
- The provider documentation lists what usage records you read, how long they are kept, and how late they appear.
- Commits are signed off (`git commit -s`).

## Things that are never accepted

- A provider that can revoke, delete or alter anything.
- A provider that reports `NotUsed` with `Full` coverage when it has not seen complete records.
- Free-form text in evidence.
