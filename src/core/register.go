package core

// Register registers all zstd-related SQL functions on the database connection.
// This is the main entry point for the extension.
func Register(conn Conn) error {
	if err := registerCompressFunctions(conn); err != nil {
		return err
	}
	if err := registerDictFunctions(conn); err != nil {
		return err
	}
	if err := registerTransparentFunctions(conn); err != nil {
		return err
	}
	return nil
}
