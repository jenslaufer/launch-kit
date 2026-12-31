package iam

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"sync"
)

// secretMemory remembers which client secret passed the slow bcrypt check, one
// per client and only in memory, as a keyed hash that also covers the stored
// hash: a rotated secret no longer matches.
type secretMemory struct{ passed sync.Map } // client id -> []byte

var secretMemoryKey = func() []byte {
	key := make([]byte, sha256.Size)
	rand.Read(key) // never fails: crypto/rand aborts the program instead
	return key
}()

func secretMAC(client *Client, secret string) []byte {
	mac := hmac.New(sha256.New, secretMemoryKey)
	mac.Write([]byte(client.SecretHash + "\x00" + secret))
	return mac.Sum(nil)
}

func (m *secretMemory) has(client *Client, secret string) bool {
	passed, ok := m.passed.Load(client.ID)
	return ok && hmac.Equal(passed.([]byte), secretMAC(client, secret))
}

func (m *secretMemory) add(client *Client, secret string) {
	m.passed.Store(client.ID, secretMAC(client, secret))
}
