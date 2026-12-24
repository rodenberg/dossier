package intake

import (
	"database/sql"
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode"

	"dossier/src/domain"
	"dossier/src/shared/database"
	"dossier/src/shared/pathkeys"
)

// maximumEmails is the number of addresses one person can hold.
const maximumEmails = 5

// personReference is a person as a document or a processor names them.
type personReference struct {
	firstName string
	lastName  string
	emails    []string
}

// parsePerson reads "Name <address>", a bare address, a name, or an object
// with name, firstName, lastName, email and emails.
func parsePerson(value any) (personReference, bool) {
	var found personReference
	switch typed := value.(type) {
	case string:
		text := strings.TrimSpace(typed)
		if address, err := mail.ParseAddress(text); err == nil {
			found.emails = []string{address.Address}
			found.firstName, found.lastName = splitName(address.Name)
		} else if !strings.Contains(text, "@") {
			found.firstName, found.lastName = splitName(text)
		}
	case map[string]any:
		text := func(keys ...string) string {
			for _, key := range keys {
				if entry, ok := typed[key].(string); ok && strings.TrimSpace(entry) != "" {
					return strings.TrimSpace(entry)
				}
			}
			return ""
		}
		found.firstName, found.lastName = text("firstName", "first_name"), text("lastName", "last_name")
		if found.firstName == "" && found.lastName == "" {
			found.firstName, found.lastName = splitName(text("name", "displayName"))
		}
		candidates := []any{text("email", "address", "emailAddress")}
		if list, ok := typed["emails"].([]any); ok {
			candidates = append(candidates, list...)
		}
		for _, candidate := range candidates {
			if entry, ok := candidate.(string); ok {
				if address, err := mail.ParseAddress(strings.TrimSpace(entry)); err == nil {
					found.emails = append(found.emails, address.Address)
				}
			}
		}
	}
	// A recorder without a display name repeats the address, or its local part,
	// as the name.
	if len(found.emails) > 0 {
		local, _, _ := strings.Cut(found.emails[0], "@")
		name := strings.TrimSpace(found.firstName + " " + found.lastName)
		if strings.Contains(name, "@") || (strings.EqualFold(name, local) && strings.ContainsAny(local, "._")) {
			found.firstName, found.lastName = "", ""
		}
	}
	if found.firstName == "" {
		found.firstName, found.lastName = found.lastName, ""
	}
	if found.firstName == "" && len(found.emails) > 0 {
		// Only an address: its local part names the person until edited.
		local, _, _ := strings.Cut(found.emails[0], "@")
		parts := strings.FieldsFunc(local, func(character rune) bool { return strings.ContainsRune("._-+", character) })
		for index, part := range parts {
			letters := []rune(part)
			letters[0] = unicode.ToUpper(letters[0])
			parts[index] = string(letters)
		}
		found.firstName, found.lastName = splitName(strings.Join(parts, " "))
	}
	return found, found.firstName != ""
}

// splitName splits "First Rest" or "Last, First".
func splitName(name string) (string, string) {
	name = strings.TrimSpace(name)
	if last, first, found := strings.Cut(name, ","); found {
		return strings.TrimSpace(first), strings.TrimSpace(last)
	}
	parts := strings.Fields(name)
	if len(parts) == 0 {
		return "", ""
	}
	return parts[0], strings.Join(parts[1:], " ")
}

// savePerson finds the person by any address, then by an unambiguous full
// name, and creates one otherwise. New addresses are added while there is
// room.
func savePerson(catalog *sql.DB, reference personReference) (string, error) {
	transaction, err := catalog.Begin()
	if err != nil {
		return "", err
	}
	defer transaction.Rollback()
	identifier := ""
	for _, email := range reference.emails {
		err := transaction.QueryRow(`SELECT person_id FROM person_emails WHERE email_key = ?`, strings.ToLower(email)).Scan(&identifier)
		if err == nil {
			break
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	nameKey := pathkeys.NameKey(strings.TrimSpace(reference.firstName + " " + reference.lastName))
	if identifier == "" {
		var count int
		var candidate sql.NullString
		if err := transaction.QueryRow(`SELECT COUNT(*), MIN(id) FROM people WHERE name_key = ?`, nameKey).Scan(&count, &candidate); err != nil {
			return "", err
		}
		// A first name alone never merges two different addresses.
		if count == 1 && (reference.lastName != "" || len(reference.emails) == 0) {
			identifier = candidate.String
		}
	}
	if identifier == "" {
		identifier = domain.NewIdentifier()
		if _, err := transaction.Exec(`INSERT INTO people (id, first_name, last_name, name_key, created_at) VALUES (?, ?, ?, ?, ?)`,
			identifier, reference.firstName, reference.lastName, nameKey, database.FormatTime(time.Now())); err != nil {
			return "", err
		}
	}
	for _, email := range reference.emails {
		// The first free position; a full person keeps what they have.
		if _, err := transaction.Exec(`INSERT OR IGNORE INTO person_emails (person_id, position, email, email_key)
			SELECT ?1, slot.position, ?2, ?3 FROM (WITH RECURSIVE slots(position) AS
			(SELECT 1 UNION ALL SELECT position + 1 FROM slots WHERE position < ?4) SELECT position FROM slots) slot
			WHERE slot.position NOT IN (SELECT position FROM person_emails WHERE person_id = ?1)
			ORDER BY slot.position LIMIT 1`, identifier, email, strings.ToLower(email), maximumEmails); err != nil {
			return "", err
		}
	}
	return identifier, transaction.Commit()
}
