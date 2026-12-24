package todos

import (
	"os/user"
	"strings"
)

// accountName is the full name of the person signed in to this computer.
func accountName() string {
	account, err := user.Current()
	if err != nil {
		return ""
	}
	if name := strings.TrimSpace(account.Name); name != "" {
		return name
	}
	return account.Username
}

// taggedTo tells whether an owner, which may list several people, names the
// person: by full name or by first name alone. A person known by one name
// also matches it followed by a surname. With no name, every todo matches.
func taggedTo(owner string, person string) bool {
	words := strings.Fields(strings.ToLower(person))
	if len(words) == 0 {
		return true
	}
	full := strings.Join(words, " ")
	separated := strings.NewReplacer(" and ", ",", "&", ",", "/", ",", ";", ",", "(", ",", ")", ",").
		Replace(strings.ToLower(owner))
	for _, part := range strings.Split(separated, ",") {
		name := strings.Join(strings.Fields(part), " ")
		if name == full || name == words[0] || (len(words) == 1 && strings.HasPrefix(name, full+" ")) {
			return true
		}
	}
	return false
}
