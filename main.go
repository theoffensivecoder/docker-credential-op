// docker-credential-op: a Docker credential helper backed by the 1Password CLI,
// with support for multiple identities ("profiles") for the same registry.
//
// Profile selection, first match wins:
//  1. DOCKER_CREDENTIAL_OP_PROFILE env var
//  2. The binary name: docker-credential-op-<profile> (symlink per profile)
//  3. "default"
//
// The usual setup is one DOCKER_CONFIG dir per identity, each with a
// config.json like {"credsStore": "op-clienta"}, and a symlink
// docker-credential-op-clienta -> docker-credential-op on $PATH. That works
// with DOCKER_CONFIG and with `docker --config`, which never exports an env var.
//
// Items are 1Password Login items in $DOCKER_CREDENTIAL_OP_VAULT (default "Docker"),
// tagged "docker-credential" and "docker-profile/<profile>", with the registry
// URL as the item's URL. Use OP_ACCOUNT to choose between 1Password accounts.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	binPrefix = "docker-credential-op"
	baseTag   = "docker-credential"
	// Docker matches on this exact string to treat "not found" as non-fatal.
	errNotFound = "credentials not found in native keychain"
	version     = "0.1.0"
)

type Credentials struct {
	ServerURL string `json:"ServerURL"`
	Username  string `json:"Username"`
	Secret    string `json:"Secret"`
}

type opItemSummary struct {
	ID                    string `json:"id"`
	Title                 string `json:"title"`
	AdditionalInformation string `json:"additional_information"`
	URLs                  []struct {
		Href    string `json:"href"`
		Primary bool   `json:"primary"`
	} `json:"urls"`
}

type opField struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Purpose string `json:"purpose"`
	Value   string `json:"value"`
}

type opItem struct {
	ID     string    `json:"id"`
	Fields []opField `json:"fields"`
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "usage: %s <store|get|erase|list|version>\n", filepath.Base(os.Args[0]))
		os.Exit(1)
	}
	h := newHelper()
	var err error
	switch os.Args[1] {
	case "get":
		err = h.get(os.Stdin, os.Stdout)
	case "store":
		err = h.store(os.Stdin)
	case "erase":
		err = h.erase(os.Stdin)
	case "list":
		err = h.list(os.Stdout)
	case "version":
		fmt.Printf("%s %s (profile %q, vault %q)\n", binPrefix, version, h.profile, h.vault)
	default:
		err = fmt.Errorf("unknown action: %s", os.Args[1])
	}
	if err != nil {
		// Docker reads errors from stdout.
		fmt.Fprintln(os.Stdout, err.Error())
		os.Exit(1)
	}
}

type helper struct {
	profile string
	vault   string
	op      string
}

func newHelper() *helper {
	h := &helper{profile: "default", op: "op"}
	if v := os.Getenv("DOCKER_CREDENTIAL_OP_VAULT"); v != "" {
		h.vault = v
	}
	if v := os.Getenv("DOCKER_CREDENTIAL_OP_BIN"); v != "" {
		h.op = v
	}
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if p, ok := strings.CutPrefix(name, binPrefix+"-"); ok && p != "" {
		h.profile = p
	}
	if v := os.Getenv("DOCKER_CREDENTIAL_OP_PROFILE"); v != "" {
		h.profile = v
	}
	return h
}

func (h *helper) profileTag() string { return "docker-profile/" + h.profile }

// normalize reduces a server URL to host[:port][/path] for comparison, so
// "https://ghcr.io", "ghcr.io" and "ghcr.io/" all match.
func normalize(s string) string {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return strings.ToLower(strings.TrimRight(s, "/"))
	}
	return strings.ToLower(u.Host) + strings.TrimRight(u.Path, "/")
}

// run invokes op, scoping the command to h.vault when one is configured.
func (h *helper) run(stdin []byte, args ...string) ([]byte, error) {
	if h.vault != "" {
		args = append(args, "--vault", h.vault)
	}
	cmd := exec.Command(h.op, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("op %s: %v: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func (h *helper) listItems() ([]opItemSummary, error) {
	out, err := h.run(nil, "item", "list",
		"--categories", "Login",
		"--tags", h.profileTag(),
		"--format", "json")
	if err != nil {
		return nil, err
	}
	var items []opItemSummary
	if len(bytes.TrimSpace(out)) == 0 {
		return items, nil
	}
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, fmt.Errorf("parsing op item list: %w", err)
	}
	return items, nil
}

func primaryURL(it opItemSummary) string {
	for _, u := range it.URLs {
		if u.Primary {
			return u.Href
		}
	}
	if len(it.URLs) > 0 {
		return it.URLs[0].Href
	}
	return ""
}

func (h *helper) find(serverURL string) (*opItemSummary, error) {
	items, err := h.listItems()
	if err != nil {
		return nil, err
	}
	want := normalize(serverURL)
	for i := range items {
		for _, u := range items[i].URLs {
			if normalize(u.Href) == want {
				return &items[i], nil
			}
		}
	}
	return nil, nil
}

func readServerURL(r io.Reader) (string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", errors.New("no server URL on stdin")
	}
	return s, nil
}

func (h *helper) get(in io.Reader, out io.Writer) error {
	serverURL, err := readServerURL(in)
	if err != nil {
		return err
	}
	it, err := h.find(serverURL)
	if err != nil {
		return err
	}
	if it == nil {
		return errors.New(errNotFound)
	}
	raw, err := h.run(nil, "item", "get", it.ID, "--reveal", "--format", "json")
	if err != nil {
		return err
	}
	var full opItem
	if err := json.Unmarshal(raw, &full); err != nil {
		return fmt.Errorf("parsing op item get: %w", err)
	}
	c := Credentials{ServerURL: serverURL}
	for _, f := range full.Fields {
		switch {
		case f.Purpose == "USERNAME" || f.ID == "username":
			c.Username = f.Value
		case f.Purpose == "PASSWORD" || f.ID == "password":
			c.Secret = f.Value
		}
	}
	if c.Secret == "" {
		return errors.New(errNotFound)
	}
	return json.NewEncoder(out).Encode(c)
}

func (h *helper) store(in io.Reader) error {
	var c Credentials
	if err := json.NewDecoder(in).Decode(&c); err != nil {
		return fmt.Errorf("decoding credentials: %w", err)
	}
	if c.ServerURL == "" {
		return errors.New("missing ServerURL")
	}
	// Replace rather than edit, so the secret only ever travels over stdin
	// and never appears in argv (visible in ps).
	if existing, err := h.find(c.ServerURL); err != nil {
		return err
	} else if existing != nil {
		if _, err := h.run(nil, "item", "delete", existing.ID, "--archive"); err != nil {
			return err
		}
	}
	tmpl := map[string]any{
		"title":    fmt.Sprintf("%s (%s)", normalize(c.ServerURL), h.profile),
		"category": "LOGIN",
		"tags":     []string{baseTag, h.profileTag()},
		"urls":     []map[string]any{{"href": c.ServerURL, "primary": true}},
		"fields": []map[string]any{
			{"id": "username", "type": "STRING", "purpose": "USERNAME", "label": "username", "value": c.Username},
			{"id": "password", "type": "CONCEALED", "purpose": "PASSWORD", "label": "password", "value": c.Secret},
		},
	}
	body, _ := json.Marshal(tmpl)
	_, err := h.run(body, "item", "create", "--format", "json")
	return err
}

func (h *helper) erase(in io.Reader) error {
	serverURL, err := readServerURL(in)
	if err != nil {
		return err
	}
	it, err := h.find(serverURL)
	if err != nil {
		return err
	}
	if it == nil {
		return errors.New(errNotFound)
	}
	_, err = h.run(nil, "item", "delete", it.ID, "--archive")
	return err
}

func (h *helper) list(out io.Writer) error {
	items, err := h.listItems()
	if err != nil {
		return err
	}
	res := map[string]string{}
	for _, it := range items {
		if u := primaryURL(it); u != "" {
			// For Login items, additional_information is the username.
			res[u] = it.AdditionalInformation
		}
	}
	return json.NewEncoder(out).Encode(res)
}
