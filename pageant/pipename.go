package pageant

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

// The name of the Pageant named pipe is made of the user name and the obfuscated window class name.
// Clients compute it themselves, so both parts have to be exactly what PuTTY computes.
const agentPipeName = `\\.\pipe\pageant.%s.%s`

func pipeName(username, suffix string) string {
	return fmt.Sprintf(agentPipeName, username, suffix)
}

// capiStringHash is the hashing step of PuTTY's capi_obfuscate_string. PuTTY hashes the data as an
// SSH string, so the SHA-256 covers a 4 byte big endian length followed by the data.
func capiStringHash(data []byte) string {
	length := make([]byte, 4)
	binary.BigEndian.PutUint32(length, uint32(len(data)))
	hash := sha256.Sum256(append(length, data...))
	return hex.EncodeToString(hash[:])
}

// principalUser cuts a user principal name at the "@", as PuTTY does.
func principalUser(principal []byte) []byte {
	if i := bytes.IndexByte(principal, '@'); i >= 0 {
		return principal[:i]
	}
	return principal
}
