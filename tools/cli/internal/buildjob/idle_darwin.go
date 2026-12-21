package buildjob

// The inherited lease guards native builds on Darwin.
func idle(string) error { return nil }
