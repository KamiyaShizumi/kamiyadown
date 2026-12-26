// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package common

import (
	"crypto/rand"
	"fmt"
)

func RandomString(length int) string {
	randomBytes := make([]byte, length)
	rand.Read(randomBytes)
	return fmt.Sprintf("%x", randomBytes)[:length]
}

type MediaFormat int
