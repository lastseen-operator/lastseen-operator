# Threat Model — lastseen-operator

The canonical, full threat model and honest limits document lives at **[docs/THREAT_MODEL.md](docs/THREAT_MODEL.md)**.

This root file is kept as a pointer so there is a single source of truth. In particular, see:

- [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md) for the complete threat model, blind spots, and security boundaries.
- [PostgreSQL Monitoring Role & `AdminSecretRef` Security Posture](docs/THREAT_MODEL.md#postgresql-monitoring-role--adminsecretref-security-posture)
- [Short-Lived Connection Blind Spot (`pg_stat_activity` Point-in-Time Sampling)](docs/THREAT_MODEL.md#short-lived-connection-blind-spot-pg_stat_activity-point-in-time-sampling)
- [SECURITY.md](SECURITY.md) for vulnerability reporting.
