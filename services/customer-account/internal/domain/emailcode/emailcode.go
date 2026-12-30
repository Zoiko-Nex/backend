// Package emailcode makes and checks the one-time code that proves someone
// reads an email address.
package emailcode

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	Lifetime = 15 * time.Minute
	Interval = time.Minute // between two codes to one address
	Attempts = 5
)

// New returns an 8-digit code and the hash to keep.
func New() (code, hash string, err error) {
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		return "", "", err
	}
	code = fmt.Sprintf("%08d", n)
	h, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.DefaultCost)
	return code, string(h), err
}

func Matches(hash, code string) bool {
	return hash != "" && bcrypt.CompareHashAndPassword([]byte(hash), []byte(code)) == nil
}

// SupportText is the email with the code a customer reads out to support staff.
func SupportText(code string) string {
	return "Your customer support code is " + code + ". Read it only to the person you are speaking with now. It works for 15 minutes. If you did not contact us, ignore this email and tell nobody the code."
}

// Text is the email that carries the code.
func Text(code string) string {
	return "Your code to confirm this email address is " + code + ". It works for 15 minutes. If you did not ask for it, ignore this email."
}
