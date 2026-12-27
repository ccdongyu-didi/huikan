package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"strings"

	"golang.org/x/crypto/argon2"
)

func randomKey(size int) string {
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func digest(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

var hashSlots = make(chan struct{}, 3)

func passwordHash(password, salt string) string {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	key := argon2.IDKey([]byte(password), []byte(salt), 2, 19*1024, 1, 32)
	return "$argon2id$v=19$m=19456,t=2,p=1$" + base64.RawStdEncoding.EncodeToString([]byte(salt)) + "$" + base64.RawStdEncoding.EncodeToString(key)
}

func matchesPassword(password, stored string) bool {
	parts := strings.Split(stored, "$")
	salt := "dummy"
	if len(parts) == 6 {
		// The first local bootstrap stored the URL-safe salt verbatim.
		if len(parts[4]) == 22 {
			salt = parts[4]
			parts[4] = base64.RawStdEncoding.EncodeToString([]byte(salt))
			stored = strings.Join(parts, "$")
		} else if raw, err := base64.RawStdEncoding.DecodeString(parts[4]); err == nil {
			salt = string(raw)
		}
	}
	return subtle.ConstantTimeCompare([]byte(passwordHash(password, salt)), []byte(stored)) == 1
}
