# Disk pressure preview

Use a fresh run after launch and doctor as described in the skill. No process fixture,
watch, gateway, or owner route is needed. Pin VERIFY_RUN to the run printed by launch.

```sh
$V state before
$V cli -- disk-preview --state-dir @STATE@ --policy @REPORT_POLICY@
$V cli -- disk-preview --json --state-dir @STATE@ --policy @REPORT_POLICY@ |
  jq -e '(.action | contains("operator only") and contains("No request sent")) and
         (.filesystems | length > 0) and
         .f03_tiers == "provisional" and .persistence_evaluation == "unavailable" and
         .device_lineage == "unavailable" and (.reason | contains("previous volumes")) and
         all(.filesystems[]; (has("history") | not) and
           all(.free, .time_to_full, .fill_rate? | objects; has("sustained") | not) and
           all(.free.transitions[]?; has("kind") and has("from") and has("to") and
             (.suppressed | type) == "boolean"))'
$V state after
diff "$($V evidence)/state-before.txt" "$($V evidence)/state-after.txt"
```

Expect exit 0, an unchanged state listing and an operator-only report. The home
filesystem reflects the host volume. Never fill it to trigger an alert. Fresh state
has no history, so time-to-full may be unknown. Check the provisional warning and unavailable checks.
Use Go fixtures for remounts and simultaneous transitions. Check the saved evidence after helper cleanup.
This proves preview behavior only. Incident recording and delivery remain unavailable.
