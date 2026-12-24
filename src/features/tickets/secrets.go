package tickets

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// secrets keeps access tokens out of the databases.
type secrets interface {
	Set(account string, secret string) error
	Get(account string) (string, error)
	Delete(account string)
}

// Both are written into a command line of security, so neither may hold a
// quote, a space or a line break.
var (
	secretPattern  = regexp.MustCompile(`^[A-Za-z0-9_.=+/-]{8,1000}$`)
	accountPattern = regexp.MustCompile(`^[A-Za-z0-9_./:-]+$`)
)

// keychain is the login keychain of macOS; service names what a token is for.
type keychain struct{ service string }

// Keychain is the keychain for the tokens of another service.
func Keychain(service string) interface {
	Set(account string, secret string) error
	Get(account string) (string, error)
	Delete(account string)
} {
	return keychain{service: service}
}

func security(input string, arguments ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/usr/bin/security", arguments...)
	command.Stdin = strings.NewReader(input)
	output, err := command.Output()
	return strings.TrimRight(string(output), "\n"), err
}

// Set passes the secret on standard input: arguments show in process lists.
func (store keychain) Set(account string, secret string) error {
	if !accountPattern.MatchString(account) || !secretPattern.MatchString(secret) {
		return errors.New("the token has characters an access token does not have")
	}
	_, err := security(fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", store.service, account, secret), "-i")
	if kept, readError := store.Get(account); err == nil && (readError != nil || kept != secret) {
		err = errors.New("the keychain did not keep the token")
	}
	return err
}

func (store keychain) Get(account string) (string, error) {
	return security("", "find-generic-password", "-s", store.service, "-a", account, "-w")
}

func (store keychain) Delete(account string) {
	_, _ = security("", "delete-generic-password", "-s", store.service, "-a", account)
}
