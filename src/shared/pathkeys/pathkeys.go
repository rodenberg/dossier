// Package pathkeys normalises dossier paths: relative paths with forward
// slashes in NFC, comparison keys that follow the case rules of the volume,
// the natural ordering of the tree and the validation of new names.
package pathkeys

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"dossier/src/shared/failures"
)

// Limits of the file system for one name and for a whole path.
const (
	MaximumNameBytes = 255
	MaximumPathBytes = 1024
)

var folder = cases.Fold()

// Normalize returns a relative path in NFC with forward slashes and no
// leading, trailing or doubled separator. The root is the empty string.
func Normalize(relativePath string) string {
	normalized := norm.NFC.String(strings.ReplaceAll(relativePath, "\\", "/"))
	normalized = strings.Trim(normalized, "/")
	if normalized == "" {
		return ""
	}
	cleaned := path.Clean(normalized)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

// Key returns the comparison key of a relative path: NFC, and case folded
// unless the volume is case sensitive. Original spelling is kept for writes.
func Key(relativePath string, caseSensitive bool) string {
	normalized := Normalize(relativePath)
	if caseSensitive {
		return normalized
	}
	return folder.String(normalized)
}

// NameKey returns the key that tells two labels apart: trimmed, NFC, case
// folded with inner whitespace collapsed. Companies, tags and aliases use it.
func NameKey(name string) string {
	return folder.String(norm.NFC.String(strings.Join(strings.Fields(name), " ")))
}

// Join joins path elements into a normalized relative path.
func Join(elements ...string) string {
	return Normalize(strings.Join(elements, "/"))
}

// Parent returns the folder of a relative path; the parent of a top-level
// item is the root, the empty string.
func Parent(relativePath string) string {
	index := strings.LastIndex(relativePath, "/")
	if index < 0 {
		return ""
	}
	return relativePath[:index]
}

// Base returns the last element of a relative path.
func Base(relativePath string) string {
	return relativePath[strings.LastIndex(relativePath, "/")+1:]
}

// Within reports whether child is parent itself or sits under it. Both are
// comparison keys or both normalized paths.
func Within(child string, parent string) bool {
	if parent == "" {
		return true
	}
	return child == parent || strings.HasPrefix(child, parent+"/")
}

// Depth is the number of elements of a relative path.
func Depth(relativePath string) int {
	if relativePath == "" {
		return 0
	}
	return strings.Count(relativePath, "/") + 1
}

// Escapes reports whether a relative path as received would leave the root:
// absolute, or holding a ".." element before normalisation.
func Escapes(relativePath string) bool {
	slashed := strings.ReplaceAll(relativePath, "\\", "/")
	if strings.HasPrefix(slashed, "/") || strings.ContainsRune(slashed, 0) {
		return true
	}
	for _, element := range strings.Split(slashed, "/") {
		if element == ".." {
			return true
		}
	}
	return false
}

// multipleSuffixes are the extensions made of more than one part.
var multipleSuffixes = []string{"tar.gz", "tar.bz2", "tar.xz", "tar.zst", "meeting.json", "d.ts"}

// Extension returns the lowercase extension of a name without its dot,
// choosing the longest recognized suffix: "tar.gz" for "site.tar.gz".
func Extension(name string) string {
	lowered := strings.ToLower(name)
	for _, suffix := range multipleSuffixes {
		if strings.HasSuffix(lowered, "."+suffix) && len(lowered) > len(suffix)+1 {
			return suffix
		}
	}
	index := strings.LastIndex(lowered, ".")
	if index <= 0 || index == len(lowered)-1 {
		return ""
	}
	return lowered[index+1:]
}

// Stem returns a name without its last extension, keeping internal dots:
// "Report.v2" for "Report.v2.pdf".
func Stem(name string) string {
	index := strings.LastIndex(name, ".")
	if index <= 0 {
		return name
	}
	return name[:index]
}

// Compare orders two names the way the tree does: natural numeric order,
// case folded and Unicode normalized, with the original text as tie breaker.
func Compare(left string, right string) int {
	if result := compareNatural(NameKey(left), NameKey(right)); result != 0 {
		return result
	}
	return strings.Compare(left, right)
}

func compareNatural(left string, right string) int {
	for left != "" && right != "" {
		leftDigits, rightDigits := leadingDigits(left), leadingDigits(right)
		if leftDigits > 0 && rightDigits > 0 {
			if result := compareNumbers(left[:leftDigits], right[:rightDigits]); result != 0 {
				return result
			}
			left, right = left[leftDigits:], right[rightDigits:]
			continue
		}
		leftRune, leftSize := utf8.DecodeRuneInString(left)
		rightRune, rightSize := utf8.DecodeRuneInString(right)
		if leftRune != rightRune {
			if leftRune < rightRune {
				return -1
			}
			return 1
		}
		left, right = left[leftSize:], right[rightSize:]
	}
	switch {
	case left == "" && right == "":
		return 0
	case left == "":
		return -1
	default:
		return 1
	}
}

func leadingDigits(text string) int {
	count := 0
	for count < len(text) && text[count] >= '0' && text[count] <= '9' {
		count++
	}
	return count
}

func compareNumbers(left string, right string) int {
	left, right = strings.TrimLeft(left, "0"), strings.TrimLeft(right, "0")
	if len(left) != len(right) {
		if len(left) < len(right) {
			return -1
		}
		return 1
	}
	return strings.Compare(left, right)
}

// ValidateName checks a new file or folder name. Edge whitespace must
// already be trimmed by the caller; interior spelling is never changed.
func ValidateName(name string) error {
	switch {
	case name == "":
		return failures.New(failures.KindNameInvalid, "Enter a name.")
	case name != strings.TrimSpace(name):
		return failures.New(failures.KindNameInvalid, "A name cannot start or end with a space.")
	case name == "." || name == "..":
		return failures.New(failures.KindNameInvalid, "\".\" and \"..\" cannot be used as names.")
	case strings.ContainsAny(name, "/\\"):
		return failures.New(failures.KindNameInvalid, "A name cannot contain a slash.")
	case strings.HasPrefix(name, "."):
		return failures.New(failures.KindNameInvalid, "A name cannot start with a period: it would be hidden.")
	case len(name) > MaximumNameBytes:
		return failures.New(failures.KindNameInvalid, "This name is too long for the file system.")
	case !utf8.ValidString(name):
		return failures.New(failures.KindNameInvalid, "This name is not valid text.")
	}
	for _, character := range name {
		if unicode.IsControl(character) {
			return failures.New(failures.KindNameInvalid, "A name cannot contain control characters.")
		}
	}
	return nil
}

// ValidateDestination checks the length of a whole destination path.
func ValidateDestination(absolutePath string) error {
	if len(absolutePath) > MaximumPathBytes {
		return failures.New(failures.KindNameInvalid, "The full path would be too long for the file system.")
	}
	return nil
}

// NumberedName returns name with " 2", " 3"... inserted before its
// extension: the first free numbered suffix is found by the caller.
func NumberedName(name string, number int) string {
	extension := Extension(name)
	if extension == "" || strings.HasPrefix(name, ".") {
		return name + " " + itoa(number)
	}
	// Extension lowercases, which can change the byte length of a character:
	// the suffix is measured in characters on the original spelling.
	stemLength := len(name)
	for range utf8.RuneCountInString(extension) + 1 {
		_, size := utf8.DecodeLastRuneInString(name[:stemLength])
		stemLength -= size
	}
	return name[:stemLength] + " " + itoa(number) + name[stemLength:]
}

func itoa(number int) string {
	if number == 0 {
		return "0"
	}
	digits := []byte{}
	for number > 0 {
		digits = append([]byte{byte('0' + number%10)}, digits...)
		number /= 10
	}
	return string(digits)
}
