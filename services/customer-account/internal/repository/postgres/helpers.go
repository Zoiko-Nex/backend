package postgres

// nullStr converts an empty Go string to a nil interface so it is written as
// SQL NULL rather than an empty string. Used for optional/nullable text columns
// so that absent values are stored as NULL (and read back as '' via COALESCE).
func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
