package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"time"
)

func runPlatform(command string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("zamap "+command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	base := fs.String("url", "http://127.0.0.1:18080", "running gateway URL")
	keyEnv := fs.String("key-env", "ZAMAP_API_KEY", "environment variable containing the gateway key")
	adminURL := fs.String("admin-url", "http://127.0.0.1:18081", "running admin URL")
	adminEnv := fs.String("admin-token-env", "ZAMAP_ADMIN_TOKEN", "environment variable containing the admin token")
	passEnv := fs.String("passphrase-env", "ZAMAP_BACKUP_PASSPHRASE", "environment variable containing the archive passphrase")
	action := ""
	if command == "sync" {
		if len(args) == 0 || (args[0] != "push" && args[0] != "pull") {
			fmt.Fprintln(stderr, "usage: zamap sync push|pull [flags]")
			return 2
		}
		action = args[0]
		args = args[1:]
	}
	if e := fs.Parse(args); e != nil {
		if e == flag.ErrHelp {
			return 0
		}
		return 2
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: 2 * time.Minute, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	call := func(url string, payload any, key, csrf string) ([]byte, error) {
		b, e := json.Marshal(payload)
		if e != nil {
			return nil, e
		}
		r, e := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
		if e != nil {
			return nil, e
		}
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		resp, e := client.Do(r)
		if e != nil {
			return nil, e
		}
		defer resp.Body.Close()
		b, e = io.ReadAll(io.LimitReader(resp.Body, 26<<20))
		if e != nil {
			return nil, e
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, b)
		}
		return b, nil
	}
	var raw []byte
	var err error
	if command == "sync" {
		if fs.NArg() != 0 {
			fmt.Fprintln(stderr, "unexpected sync arguments")
			return 2
		}
		if !validEnvName(*passEnv) || !validEnvName(*adminEnv) {
			fmt.Fprintln(stderr, "invalid environment variable name")
			return 2
		}
		pass := os.Getenv(*passEnv)
		if strings.TrimSpace(pass) == "" {
			fmt.Fprintln(stderr, "sync requires the archive passphrase environment variable")
			return 2
		}
		var login []byte
		login, err = call(strings.TrimRight(*adminURL, "/")+"/admin/session", map[string]string{"token": os.Getenv(*adminEnv)}, "", "")
		if err == nil {
			var session struct {
				CSRF string `json:"csrf"`
			}
			err = json.Unmarshal(login, &session)
			if err == nil {
				raw, err = call(strings.TrimRight(*adminURL, "/")+"/admin/sync/"+action, map[string]string{"passphrase": pass}, "", session.CSRF)
			}
		}
	} else {
		if !validEnvName(*keyEnv) {
			fmt.Fprintln(stderr, "invalid key environment variable")
			return 2
		}
		key := os.Getenv(*keyEnv)
		if key == "" {
			fmt.Fprintln(stderr, "set "+*keyEnv+" to an existing gateway key")
			return 2
		}
		name := "web_search"
		var in json.RawMessage
		if command == "search" {
			if fs.NArg() == 0 {
				fmt.Fprintln(stderr, "search query required")
				return 2
			}
			in, _ = json.Marshal(map[string]string{"query": strings.Join(fs.Args(), " ")})
		} else {
			if fs.NArg() != 2 || !json.Valid([]byte(fs.Arg(1))) {
				fmt.Fprintln(stderr, "usage: zamap tool [flags] <name> <json-args>")
				return 2
			}
			name = fs.Arg(0)
			in = json.RawMessage(fs.Arg(1))
		}
		raw, err = call(strings.TrimRight(*base, "/")+"/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": in}}, key, "")
		if err == nil {
			var response struct {
				Error  json.RawMessage `json:"error"`
				Result struct {
					IsError bool `json:"isError"`
				} `json:"result"`
			}
			if json.Unmarshal(raw, &response) != nil {
				err = fmt.Errorf("invalid MCP response")
			} else if len(response.Error) > 0 || response.Result.IsError {
				fmt.Fprintln(stderr, string(raw))
				return 1
			}
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "zamap error:", err)
		return 1
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}
