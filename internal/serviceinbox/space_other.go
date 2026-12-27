//go:build !darwin && !linux

package serviceinbox

// The packaged recipient targets Linux. Other platforms without this
// counter still report write errors and enforce the journal limits.
func availableBytes(string) (uint64, error) { return 0, errNoDiskStats }
