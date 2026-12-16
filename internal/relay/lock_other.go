//go:build !unix

package relay

// lockFile is a no-op where flock is not available. The relay server runs on
// Linux; only the in-process mutex guards the store here.
func lockFile(path string) (unlock func(), err error) {
	return func() {}, nil
}
