# Feedback template

Use this for an issue or an interview. Answer what you can.

**Do not include** Secret values, passwords, tokens, connection strings, hostnames,
IP addresses, customer names, or raw logs. Use placeholders such as `db-1` and
`payments-api`. If you are unsure whether something is sensitive, leave it out.

## 1. Setup (a few words each)

- Lastseen version or commit:
- Kubernetes version and distribution:
- PostgreSQL version and where it runs (in-cluster, managed service, VM):
- Stage reached in [SAFETY_CHECKLIST.md](SAFETY_CHECKLIST.md): 1, 2 or 3
- Shadow mode on? yes / no

## 2. Verdict versus reality

For each rotation you compared:

| Rotation (placeholder name) | Verdict and reason codes | What was actually true | Match? |
| --- | --- | --- | --- |
|  |  |  |  |

- Did any verdict say `SafeToRevoke` while something still used the old credential?
  (This is a false go-ahead. Please describe the consumer in general terms: a CronJob,
  a pooled connection, an outside script.)
- If yes, how long after the verdict did the use appear?

## 3. False-block friction

- Which reason code blocked you most often?
- How long were you blocked, compared with when you judge it was fine to proceed?
- Did `LS-CONSUMER-INFERRED-UNVERIFIED` appear for CronJobs between their runs?
  How did you handle it?
- What would have made a block easier to act on? (A clearer message, a
  shorter path to the owner, something else.)

## 4. CronJob and schedule patterns

- How many CronJobs read the credential?
- Typical schedules (for example nightly, weekly, monthly, end of quarter):
- Longest period between runs:
- Jobs that run only on demand, or that you suspend most of the time:
- Is the `scheduleSlackPercent` default enough for your schedules?

## 5. Provider requests

Tick any you would need, and say what it would unlock:

- [ ] MySQL
- [ ] AWS RDS with IAM authentication
- [ ] HashiCorp Vault (dynamic or static database roles)
- [ ] Another database or identity provider:

## 6. Blind spots

- Which consumers could not be seen by Lastseen in your environment? (Runtime reads of
  the Kubernetes API, other clusters, laptops, scripts, connection poolers.)
- Do you use a pooler such as PgBouncer between clients and the database? (This
  changes what the database can see.)
- Any connection pattern shorter than 15 seconds, or idle for hours, that you know
  about?

## 7. Everything else

- What did you expect that did not happen?
- What did you almost do because of a verdict that you later decided was wrong?
- May we quote anything in this template in public, without your name or your
  company's name? yes / no
