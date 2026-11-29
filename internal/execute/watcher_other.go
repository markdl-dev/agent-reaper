//go:build !darwin

package execute

// NewWatcher reports that program-replacement watching is unavailable: Linux
// would need the netlink process connector (CAP_NET_ADMIN), so apply refuses
// there (research R9).
func NewWatcher() (Watcher, error) { return nil, ErrUnsupported }
