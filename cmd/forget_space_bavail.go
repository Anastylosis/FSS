package cmd

// bavailBytes converts a block count and size; Bavail is signed on FreeBSD and
// negative once the reserve is in use, which means nothing is available.
func bavailBytes(bavail int64, bsize uint64) (uint64, bool) {
	if bavail < 0 {
		return 0, true
	}
	return uint64(bavail) * bsize, true
}
