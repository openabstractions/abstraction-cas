package cas

import "github.com/openabstractions/abstraction-identity/fileid"

// exchangeHeld answers false on macOS: the replace is the last look and a
// plain renameat (CAS-POSIX-ENTRY ruling 3 names the exchange for Linux).
func exchangeHeld(heldFolder, string, string, fileid.Handle) (bool, error) { return false, nil }
