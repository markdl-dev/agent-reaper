# Policy File Contract (v1)

TOML. Unknown keys, wrong types or out-of-bounds values are errors (exit 4).

```toml
version = 1

[sampling]
window = "1s"             # "0s" disables sampling; otherwise >= 10ms*100/idle_cpu_percent (1s at 1%), <= 10s
idle_cpu_percent = 1.0    # > 0 and <= 100

[classify]
grace_period = "10m"      # 5s..24h

[[protect]]
name = "my-backup-agent"
executable = "/usr/local/bin/backupd"   # exact path or basename (no wildcards)
# service_label = "com.example.backup"  # exact launchd label
# harness = "codex"                     # harness enum
# role = "dev-server"                   # role enum
reason = "Nightly backup daemon"

[[override]]
name = "allow-multiplexer-children"
unprotect_class = "multiplexer"         # built-in class id
reason = "Testing only"
```

Rules: each `[[protect]]` needs `name`, `reason` and at least one matcher; matchers within
one rule are ANDed. Built-in classes: `self`, `other-user`, `service`, `gateway`,
`harness-supervised`, `multiplexer`, `runtime`, `terminal`, `live-parent-mcp`,
`harness-browser`, `live-session-child`.
`self` and `other-user` cannot be overridden (error).
