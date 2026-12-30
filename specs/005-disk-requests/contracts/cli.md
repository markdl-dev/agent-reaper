# CLI contract

agent-reaper disk-preview [--json] accepts the status policy and state directory options.
Read current F03 filesystem tiers and transitions. Skip agent and network probes.
Show sample history quality, cooldown, operator action and unavailable providers.
Exit 0 for a produced report including degraded evidence, 2 for usage, 4 for policy.
No send, reply, persistence or cleanup command is available in A or B.

Future contact requires explicit confirmation of exact evidence and destination after
fresh validation. Use authenticated, ordered replies bound to recipient and correlation.
No fallback destination. Keep delivery unavailable until C acceptance.

Metric transitions appear in F03 order. Each entry in the JSON transitions array
has kind, from, to and suppressed. An empty array may be omitted. Text marks
suppression on each affected event. The metric-level suppressed field reflects
F03 tier entry suppression independently of availability events. Text retains
that marker unless a suppressed tier transition to the same tier already shows it.

The preview uses the ordinary F03 status history window. The timestamp and
`available_bytes` describe the current sample. Missing bytes are null.
`sample_history` describes the stream only (current, stale, incomplete or unavailable).
`f03_tiers` is always provisional. Both `persistence_evaluation` and `device_lineage`
are unavailable. Text and JSON explain that inherited tiers can reflect previous
volumes and only the integrated workflow in increment C can verify continuity and
persistence. No per-volume history verdict or sustained flag is emitted.

The JSON history_stale and history_incomplete flags are independent. When both
apply, sample_history is stale and text preserves both flags. Incomplete records
never hide that F03 discarded stale state.
