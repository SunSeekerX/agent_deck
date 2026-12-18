// Package wslfile defines the private disk operation protocol between AgentDeck and its embedded WSL helper.
package wslfile

// Paths are raw bytes. JSON encodes them losslessly, including non-UTF-8 Linux names.
type Item struct {
	Path     []byte
	Expected *Identity
}

type Identity struct {
	Device   uint64
	Inode    uint64
	BirthSec int64
	BirthNS  uint32
	Kind     uint16
}

type Result struct {
	Index                               int
	Identity                            Identity
	Missing, Mismatch, Removed, Started bool
	Files, Dirs                         uint64
	Freed                               int64
	Error                               string
}
