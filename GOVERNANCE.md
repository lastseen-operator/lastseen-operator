# Governance

lastseen-operator is maintainer-led. Maintainers are listed in MAINTAINERS.md.

## Decisions

- Everyday changes: one maintainer review and passing CI.
- Anything that changes the API, a safety guarantee, or the project's scope needs an architecture decision record in docs/adr, written as a pull request, with at least a week for comment.
- The advisory-only guarantee (docs/adr/001) can be lifted only by a new ADR.
- When maintainers disagree, they seek consensus. If none is reached, the maintainer who owns the affected area decides and records why in the ADR.

## Becoming a maintainer

A contributor can be nominated by any maintainer after showing all of the following:

1. At least five merged, non-trivial pull requests over at least three months.
2. Reviews of other people's pull requests that caught real issues.
3. Familiarity with the zero-secret rules and the advisory-only guarantee, shown in their changes.
4. Agreement to follow the Code of Conduct and the DCO.

Existing maintainers approve by lazy consensus: a nomination is accepted if no maintainer objects within seven days.

## Stepping down and inactivity

A maintainer who has been inactive for six months may be moved to emeritus status by the other maintainers. A maintainer may step down at any time.

## Current limitation

There is one maintainer today. Until there are two, a single person approves changes and the organization has a single owner.
