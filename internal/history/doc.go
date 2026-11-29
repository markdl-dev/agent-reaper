// Package history stores monitoring samples as append-only, per-day JSONL
// segments under <state>/samples/ (spec 003, FR-024…FR-030). It only creates
// and appends segment files; prune.go alone deletes, and only the tool's own
// expired or over-cap segments. Nothing is renamed, rewritten or truncated.
package history
