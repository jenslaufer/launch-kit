package iam

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"sync"

	"golang.org/x/sync/singleflight"
)

// secretMemory remembers which client secret passed the slow bcrypt check, one
// per client and only in memory, as a keyed hash that also covers the stored
// hash: a rotated secret no longer matches.
type secretMemory struct {
	passed  sync.Map           // client id -> MAC, a string
	running singleflight.Group // by client id and MAC
}

// secretCheck is the outcome of a check: passed, or refused by a rate limit.
type secretCheck struct {
	ok, limited bool
	retryAfter  int
}

var secretMemoryKey = func() []byte {
	key := make([]byte, sha256.Size)
	rand.Read(key) // never fails: crypto/rand aborts the program instead
	return key
}()

// check reports whether the secret passed before, else runs slow and remembers
// a pass. Calls with the same secret at the same time share one run.
func (m *secretMemory) check(client *Client, secret string, slow func() secretCheck) secretCheck {
	h := hmac.New(sha256.New, secretMemoryKey)
	h.Write([]byte(client.SecretHash + "\x00" + secret))
	mac := string(h.Sum(nil))
	passed := func() bool {
		known, ok := m.passed.Load(client.ID)
		return ok && hmac.Equal([]byte(known.(string)), []byte(mac))
	}
	if passed() {
		return secretCheck{ok: true}
	}
	result, _, _ := m.running.Do(client.ID+mac, func() (any, error) {
		if passed() { // the run before this one has just ended
			return secretCheck{ok: true}, nil
		}
		c := slow()
		if c.ok {
			m.passed.Store(client.ID, mac)
		}
		return c, nil
	})
	return result.(secretCheck)
}
