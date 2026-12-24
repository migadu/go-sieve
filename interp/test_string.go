package interp

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

type Match string

const (
	MatchContains Match = "contains"
	MatchIs       Match = "is"
	MatchMatches  Match = "matches"
	MatchValue    Match = "value"
	MatchCount    Match = "count"
	MatchRegex    Match = "regex"
)

type Comparator string

const (
	ComparatorOctet          Comparator = "i;octet"
	ComparatorASCIICaseMap   Comparator = "i;ascii-casemap"
	ComparatorASCIINumeric   Comparator = "i;ascii-numeric"
	ComparatorUnicodeCaseMap Comparator = "i;unicode-casemap"

	DefaultComparator = ComparatorASCIICaseMap
)

type AddressPart string

const (
	LocalPart AddressPart = "localpart"
	Domain    AddressPart = "domain"
	All       AddressPart = "all"
	// RFC 5233 subaddress extension
	User   AddressPart = "user"
	Detail AddressPart = "detail"
)

// SubaddressSeparator is the character sequence that separates user from detail
// in subaddresses. The default is "+" but can be configured.
var SubaddressSeparator = "+"

func split(addr string) (mailbox, domain string, err error) {
	if strings.EqualFold(addr, "postmaster") {
		return addr, "", nil
	}

	indx := strings.LastIndexByte(addr, '@')
	if indx == -1 {
		return "", "", errors.New("address: missing at-sign")
	}
	mailbox = addr[:indx]
	domain = addr[indx+1:]
	if mailbox == "" {
		return "", "", errors.New("address: empty local-part")
	}
	if domain == "" {
		return "", "", errors.New("address: empty domain")
	}
	return
}

var ErrComparatorMatchUnsupported = fmt.Errorf("match-comparator combination not supported")

// numericValue returns the number i;ascii-numeric reads in s, or nil for
// positive infinity. RFC 4790 §9.1.1: "US-ASCII digits (0x30 to 0x39)
// represent digits of the numbers. Before converting from string to integer,
// the input string is truncated at the first non-digit character. All input is
// valid; strings that do not start with a digit represent positive infinity."
// So "4.90" is 4, and "-1" is infinity. A number too large for a uint64 is
// taken for infinity as well.
func numericValue(s string) *uint64 {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	number, err := strconv.ParseUint(s[:end], 10, 64)
	if err != nil { // no digits, or too large
		return nil
	}
	return &number
}

func testString(ctx context.Context, comparator Comparator, match Match, rel Relational, value, key string) (bool, []string, error) {
	switch comparator {
	case ComparatorOctet:
		switch match {
		case MatchContains:
			return strings.Contains(value, key), nil, nil
		case MatchIs:
			return value == key, nil, nil
		case MatchMatches:
			return matchOctet(ctx, key, value, false)
		case MatchRegex:
			return matchRegex(ctx, nil, comparator, key, value)
		case MatchValue:
			return rel.CompareString(value, key), nil, nil
		case MatchCount:
			panic("testString should not be used with MatchCount")
		}
	case ComparatorASCIINumeric:
		switch match {
		case MatchContains:
			return false, nil, ErrComparatorMatchUnsupported
		case MatchIs:
			lhsNum := numericValue(value)
			rhsNum := numericValue(key)
			return RelEqual.CompareNumericValue(lhsNum, rhsNum), nil, nil
		case MatchMatches:
			return false, nil, ErrComparatorMatchUnsupported
		case MatchRegex:
			return false, nil, ErrComparatorMatchUnsupported
		case MatchValue:
			lhsNum := numericValue(value)
			rhsNum := numericValue(key)
			return rel.CompareNumericValue(lhsNum, rhsNum), nil, nil
		case MatchCount:
			panic("testString should not be used with MatchCount")
		}
	case ComparatorASCIICaseMap:
		switch match {
		case MatchContains:
			value = toLowerASCII(value)
			key = toLowerASCII(key)
			return strings.Contains(value, key), nil, nil
		case MatchIs:
			value = toLowerASCII(value)
			key = toLowerASCII(key)
			return value == key, nil, nil
		case MatchMatches:
			return matchOctet(ctx, key, value, true)
		case MatchRegex:
			return matchRegex(ctx, nil, comparator, key, value)
		case MatchValue:
			value = toLowerASCII(value)
			key = toLowerASCII(key)
			return rel.CompareString(value, key), nil, nil
		case MatchCount:
			panic("testString should not be used with MatchCount")
		}
	case ComparatorUnicodeCaseMap:
		switch match {
		case MatchContains:
			value = strings.ToLower(value)
			key = strings.ToLower(key)
			return strings.Contains(value, key), nil, nil
		case MatchIs:
			return strings.EqualFold(value, key), nil, nil
		case MatchMatches:
			return matchUnicode(ctx, key, value, true)
		case MatchRegex:
			return matchRegex(ctx, nil, comparator, key, value)
		case MatchValue:
			value = toLowerASCII(value)
			key = toLowerASCII(key)
			return rel.CompareString(value, key), nil, nil
		case MatchCount:
			panic("testString should not be used with MatchCount")
		}
	}
	return false, nil, nil
}

// splitSubaddress splits a local-part into user and detail parts
// using the SubaddressSeparator. If no separator is found, user is the
// entire local-part and detail is empty.
func splitSubaddress(localPart string) (user, detail string) {
	idx := strings.Index(localPart, SubaddressSeparator)
	if idx == -1 {
		// No separator found - entire local-part is the user
		return localPart, ""
	}
	return localPart[:idx], localPart[idx+len(SubaddressSeparator):]
}

func testAddress(ctx context.Context, d *RuntimeData, matcher matcherTest, part AddressPart, address string) (bool, error) {
	if address == "<>" {
		address = ""
	}

	var valueToCompare string
	if address != "" {
		switch part {
		case LocalPart:
			localPart, _, err := split(address)
			if err != nil {
				return false, nil
			}
			valueToCompare = localPart
		case Domain:
			_, domain, err := split(address)
			if err != nil {
				return false, nil
			}
			valueToCompare = domain
		case All:
			valueToCompare = address
		case User:
			// RFC 5233: :user is the user sub-part of the local-part
			localPart, _, err := split(address)
			if err != nil {
				return false, nil
			}
			user, _ := splitSubaddress(localPart)
			valueToCompare = user
		case Detail:
			// RFC 5233: :detail is the detail sub-part of the local-part
			// If no detail exists, the address fails to match any key
			localPart, _, err := split(address)
			if err != nil {
				return false, nil
			}
			_, detail := splitSubaddress(localPart)
			if detail == "" && !strings.Contains(localPart, SubaddressSeparator) {
				// No separator found - fail to match (RFC 5233 Section 4)
				return false, nil
			}
			valueToCompare = detail
		}
	}

	ok, err := matcher.tryMatch(ctx, d, valueToCompare)
	if err != nil {
		return false, err
	}
	return ok, nil
}

func toLowerASCII(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		hasUpper = hasUpper || ('A' <= c && c <= 'Z')
	}
	if !hasUpper {
		return s
	}
	var (
		b   strings.Builder
		pos int
	)
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
			if pos < i {
				b.WriteString(s[pos:i])
			}
			b.WriteByte(c)
			pos = i + 1
		}
	}
	if pos < len(s) {
		b.WriteString(s[pos:])
	}
	return b.String()
}

// matchRegex matches value against the :regex key pattern under comparator
// and returns the capture groups, which hold the value's own text whatever the
// comparator. setKey only checks a key (checkRegex); it is compiled when its
// test runs, through regexes, which keeps it for the next value, or each time
// when regexes is nil.
func matchRegex(ctx context.Context, regexes *regexCache, comparator Comparator, pattern, value string) (bool, []string, error) {
	matcher, err := regexes.compile(pattern, comparator)
	if err != nil {
		return false, nil, err
	}
	matches, err := matcher.FindSubmatch(ctx, value)
	if err != nil {
		return false, nil, err
	}
	return matches != nil, matches, nil
}

// Cache admission caps key count, weighted program size, and the conservative
// retained-byte charge. Program instructions alone omit Unicode rune arrays,
// one-pass lookahead copies and transformed expression strings.
const (
	regexCacheMaxKeys = 1000
	regexCacheMaxSize = 100000
)

type regexCacheKey struct {
	comparator Comparator
	pattern    string
}

// regexCache keeps the :regex keys an execution has compiled, so that a key
// is compiled once, not again for every value its test matches it against or
// for every test with the same key. Pigeonhole likewise compiles a key once
// per match operation and reuses it for every value (mcht_regex_match_keys).
// A key past a count, program-size or retained-byte budget is compiled each time it
// is matched.
type regexCache struct {
	matchers map[regexCacheKey]*SafeRegexMatcher
	size     int
	bytes    int
}

func (c *regexCache) compile(pattern string, comparator Comparator) (*SafeRegexMatcher, error) {
	if c == nil {
		return compileSafeRegexFor(pattern, comparator, DefaultRegexLimits)
	}
	// Reject oversized text before hashing or cloning it. Only supported,
	// bounded comparator names become owned cache keys.
	if len(pattern) > DefaultRegexLimits.MaxPatternLength {
		return compileSafeRegexFor(pattern, comparator, DefaultRegexLimits)
	}
	switch comparator {
	case ComparatorOctet, ComparatorASCIICaseMap, ComparatorUnicodeCaseMap:
	default:
		return compileSafeRegexFor(pattern, comparator, DefaultRegexLimits)
	}
	key := regexCacheKey{comparator: comparator, pattern: pattern}
	if matcher, ok := c.matchers[key]; ok {
		return matcher, nil
	}
	// Own bounded copies before compiling: a short substring may otherwise
	// keep an arbitrarily large source buffer alive through regexp.expr or
	// the map key. Captured input values are never stored in the cache.
	pattern = strings.Clone(pattern)
	key.pattern = pattern
	key.comparator = Comparator(strings.Clone(string(comparator)))
	matcher, err := compileSafeRegexFor(pattern, comparator, DefaultRegexLimits)
	if err != nil {
		return nil, err
	}
	if len(c.matchers) < regexCacheMaxKeys && c.size+matcher.size <= regexCacheMaxSize && matcher.cacheBytes <= regexCacheMaxBytes-c.bytes {
		if c.matchers == nil {
			c.matchers = make(map[regexCacheKey]*SafeRegexMatcher)
		}
		c.matchers[key] = matcher
		c.size += matcher.size
		c.bytes += matcher.cacheBytes
	}
	return matcher, nil
}
