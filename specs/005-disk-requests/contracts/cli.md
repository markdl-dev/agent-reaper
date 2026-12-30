# CLI contract

agent-reaper disk-preview [--json] accepts the status policy and state directory options.
Read current F03 filesystem tiers and transitions. Skip agent and network probes.
Show history quality, persistence and cooldown, operator action and unavailable providers.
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
Preview reads
the larger of the ordinary history window and persistence plus maximum gap.

Top-level `history` describes the sample stream. Each filesystem has its own
`history` value. A current stream can still contain a filesystem with uncertain
history. The preview compares the device with the latest record for the same
display key and checks every recorded sample back to each carried non-OK tier's
exact F03 entry time. A missing entry in the bounded history yields
`tier entry sample missing` even when the latest devices match. Once F03 clears
the tier, its old entry no longer affects the check. Current available bytes
remain independent of the provisional tier.
A changed or unknown device, missing or ambiguous match, unavailable
reading or unusable history yields `uncertain` and a `history_reason` in JSON.
Text shows the reason beside the filesystem. Preserve provisional F03 tiers
and events, but withhold sustained indications for that filesystem.

An unreadable-to-readable event at the exact start of the persistence interval
can begin coverage. An unreadable event at that instant or any availability
transition later in the interval breaks coverage for that subject.
