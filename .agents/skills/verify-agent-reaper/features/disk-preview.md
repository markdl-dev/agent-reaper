# Disk pressure preview

Use a fresh run after launch and doctor as described in the skill. No process fixture,
watch, gateway, or owner route is needed. Pin VERIFY_RUN to the run printed by launch.

```sh
$V state before
$V cli -- disk-preview --state-dir @STATE@ --policy @REPORT_POLICY@
$V cli -- disk-preview --json --state-dir @STATE@ --policy @REPORT_POLICY@ |
  jq -e '(.action | contains("operator only") and contains("No request sent")) and
         (.filesystems | length > 0) and
         all(.filesystems[]; (.free.sustained | type) == "boolean" and
           all(.free.transitions[]?; has("kind") and has("from") and has("to") and
             (.suppressed | type) == "boolean"))'
$V state after
diff "$($V evidence)/state-before.txt" "$($V evidence)/state-after.txt"
```

Expect exit 0, an unchanged state listing and an operator-only report. The home
filesystem reflects the host volume. Never fill it to trigger an alert. Fresh state
has no history, so time-to-full may be unknown. Use the Go fixtures for sustained
pressure and simultaneous transitions. Check the saved evidence after helper cleanup.
This proves preview behavior only. Incident recording and delivery remain unavailable.
