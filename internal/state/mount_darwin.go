package state

// Darwin identifies the mount by the device in the existing stat result.
func mountID(_ int, _ string, device uint64) (uint64, error) {
	return device, nil
}
