package runways

import "strings"

// The longest an airport code and a runway designator may be, in bytes.
// OurAirports' own idents run to seven characters ("US-0001"); a designator is
// at most three digits and a letter in practice, and four leaves room for none
// of the junk the source also carries.
const (
	maxAirportIdent = 8
	maxDesignator   = 4
)

// charsOK reports whether text is between minLen and maxLen bytes long and every
// byte passes allowed. It works on bytes on purpose: every accepted byte is
// ASCII, so a multi-byte character fails on its first byte.
func charsOK(text string, minLen, maxLen int, allowed func(byte) bool) bool {
	if len(text) < minLen || len(text) > maxLen {
		return false
	}

	for index := range len(text) {
		if !allowed(text[index]) {
			return false
		}
	}

	return true
}

// isUpper accepts A to Z.
func isUpper(char byte) bool { return char >= 'A' && char <= 'Z' }

// isUpperDigit accepts A to Z and 0 to 9, which is what a designator and a
// GPS code are made of.
func isUpperDigit(char byte) bool { return isUpper(char) || (char >= '0' && char <= '9') }

// isAirportByte adds the hyphen OurAirports' own idents use.
func isAirportByte(char byte) bool { return isUpperDigit(char) || char == '-' }

// asciiUpper upper-cases a to z and leaves every other rune alone. The
// standard ToUpper would turn a Turkish dotless i into an ASCII I, and a
// designator that only passes the check because of that is not one.
func asciiUpper(text string) string {
	return strings.Map(func(char rune) rune {
		if char >= 'a' && char <= 'z' {
			return char - 'a' + 'A'
		}

		return char
	}, text)
}
