package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const version = "0.1.0"

// errSilent exits non-zero when the command already printed its result.
var errSilent = errors.New("failed")

func main() {
	if err := run(os.Args[1:]); err != nil {
		if !errors.Is(err, errSilent) {
			printJSON(os.Stderr, map[string]any{"error": err.Error()})
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: planeis <auth|projects|labels|issues> ... (--version for version)")
	}

	switch args[0] {
	case "--version", "version":
		printJSON(os.Stdout, map[string]any{"version": version})
		return nil
	case "auth":
		return runAuth(args[1:])
	case "projects":
		return runProjects(args[1:])
	case "labels":
		return runLabels(args[1:])
	case "issues":
		return runIssues(args[1:])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printJSON(w *os.File, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// parseFlags rejects leftover arguments, so an unquoted --body is never cut
// short in silence, and keeps flag errors inside the JSON error output.
func parseFlags(fs *flag.FlagSet, args []string) error {
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		var flags []string
		fs.VisitAll(func(f *flag.Flag) { flags = append(flags, "--"+f.Name) })
		return fmt.Errorf("%w (flags: %s)", err, strings.Join(flags, " "))
	}
	return noArgs(fs.Args())
}

func noArgs(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected arguments %q (quote values that contain spaces)", args)
	}
	return nil
}

// list keeps empty results as [] instead of null.
func list[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// --- auth ---

func runAuth(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: planeis auth <login|status>")
	}
	switch args[0] {
	case "login":
		fs := flag.NewFlagSet("auth login", flag.ContinueOnError)
		baseURL := fs.String("base-url", "", "Plane instance base URL, e.g. https://plane.example.com")
		workspace := fs.String("workspace", "", "workspace slug")
		apiKey := fs.String("api-key", "", "workspace API key")
		if err := parseFlags(fs, args[1:]); err != nil {
			return err
		}
		if *baseURL == "" || *workspace == "" || *apiKey == "" {
			return fmt.Errorf("--base-url, --workspace and --api-key are all required")
		}
		cfg := Config{BaseURL: strings.TrimRight(*baseURL, "/"), Workspace: *workspace, APIKey: *apiKey}
		if err := saveConfig(cfg); err != nil {
			return err
		}
		printJSON(os.Stdout, map[string]any{"saved": true, "base_url": cfg.BaseURL, "workspace": cfg.Workspace})
		return nil
	case "status":
		if err := noArgs(args[1:]); err != nil {
			return err
		}
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		client := newClient(cfg)
		_, err = client.listProjects()
		authenticated := err == nil
		out := map[string]any{
			"authenticated": authenticated,
			"base_url":      cfg.BaseURL,
			"workspace":     cfg.Workspace,
		}
		if err != nil {
			out["error"] = err.Error()
		}
		printJSON(os.Stdout, out)
		if !authenticated {
			return errSilent
		}
		return nil
	default:
		return fmt.Errorf("unknown auth subcommand %q", args[0])
	}
}

func clientFromConfig() (*Client, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return newClient(cfg), nil
}

// --- projects ---

func runProjects(args []string) error {
	if len(args) == 0 || args[0] != "list" {
		return fmt.Errorf("usage: planeis projects list")
	}
	if err := noArgs(args[1:]); err != nil {
		return err
	}
	client, err := clientFromConfig()
	if err != nil {
		return err
	}
	projects, err := client.listProjects()
	if err != nil {
		return err
	}
	printJSON(os.Stdout, list(projects))
	return nil
}

// --- labels ---

func runLabels(args []string) error {
	if len(args) == 0 || args[0] != "list" {
		return fmt.Errorf("usage: planeis labels list --project <ref>")
	}
	fs := flag.NewFlagSet("labels list", flag.ContinueOnError)
	projectRef := fs.String("project", "", "project identifier or name")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if *projectRef == "" {
		return fmt.Errorf("--project is required")
	}
	client, err := clientFromConfig()
	if err != nil {
		return err
	}
	project, err := client.resolveProject(*projectRef)
	if err != nil {
		return err
	}
	labels, err := client.listLabels(project.ID)
	if err != nil {
		return err
	}
	printJSON(os.Stdout, list(labels))
	return nil
}

// --- issues ---

func runIssues(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: planeis issues <create|read|update|comment>")
	}
	switch args[0] {
	case "create":
		return runIssuesCreate(args[1:])
	case "read":
		return runIssuesRead(args[1:])
	case "update":
		return runIssuesUpdate(args[1:])
	case "comment":
		return runIssuesComment(args[1:])
	default:
		return fmt.Errorf("unknown issues subcommand %q", args[0])
	}
}

func runIssuesCreate(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: planeis issues create <title> --project <ref> [--description <text>] [--labels a,b] [--priority urgent|high|medium|low|none] [--parent <PROJ-1>]")
	}
	title := args[0]
	fs := flag.NewFlagSet("issues create", flag.ContinueOnError)
	projectRef := fs.String("project", "", "project identifier or name")
	description := fs.String("description", "", "issue description (plain text)")
	labels := fs.String("labels", "", "comma-separated label names")
	priority := fs.String("priority", "", "urgent|high|medium|low|none")
	parent := fs.String("parent", "", "parent issue id, e.g. PROJ-1")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if *projectRef == "" {
		return fmt.Errorf("--project is required")
	}
	var labelNames []string
	if *labels != "" {
		labelNames = strings.Split(*labels, ",")
	}

	client, err := clientFromConfig()
	if err != nil {
		return err
	}
	project, issue, err := client.createIssue(createIssueParams{
		Title:       title,
		ProjectRef:  *projectRef,
		Description: *description,
		LabelNames:  labelNames,
		Priority:    *priority,
		Parent:      *parent,
	})
	if err != nil {
		return err
	}
	printJSON(os.Stdout, map[string]any{
		"id":         issue.ID,
		"identifier": fmt.Sprintf("%s-%d", project.Identifier, issue.SequenceID),
		"title":      issue.Name,
		"priority":   issue.Priority,
		"url":        buildIssueURL(client.cfg, project.Identifier, issue.SequenceID),
	})
	return nil
}

func runIssuesRead(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: planeis issues read <ID> [--with-comments] [--with-links]")
	}
	id := args[0]
	fs := flag.NewFlagSet("issues read", flag.ContinueOnError)
	withComments := fs.Bool("with-comments", false, "include comments")
	withLinks := fs.Bool("with-links", false, "include external links (e.g. mirrored GitHub issue)")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}

	client, err := clientFromConfig()
	if err != nil {
		return err
	}
	project, issue, comments, links, err := client.readIssue(id, *withComments, *withLinks)
	if err != nil {
		return err
	}
	out := map[string]any{
		"id":          issue.ID,
		"identifier":  fmt.Sprintf("%s-%d", project.Identifier, issue.SequenceID),
		"title":       issue.Name,
		"description": issue.Description,
		"priority":    issue.Priority,
		"state":       issue.State,
		"url":         buildIssueURL(client.cfg, project.Identifier, issue.SequenceID),
	}
	if *withComments {
		out["comments"] = list(comments)
	}
	if *withLinks {
		out["links"] = list(links)
	}
	printJSON(os.Stdout, out)
	return nil
}

func runIssuesUpdate(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: planeis issues update <ID> --status <state-name>")
	}
	id := args[0]
	fs := flag.NewFlagSet("issues update", flag.ContinueOnError)
	status := fs.String("status", "", "target state name, e.g. \"In Progress\"")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if *status == "" {
		return fmt.Errorf("--status is required")
	}

	client, err := clientFromConfig()
	if err != nil {
		return err
	}
	project, issue, err := client.updateIssueStatus(id, *status)
	if err != nil {
		return err
	}
	printJSON(os.Stdout, map[string]any{
		"id":         issue.ID,
		"identifier": fmt.Sprintf("%s-%d", project.Identifier, issue.SequenceID),
		"state":      issue.State,
	})
	return nil
}

func runIssuesComment(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: planeis issues comment <ID> --body <text>")
	}
	id := args[0]
	fs := flag.NewFlagSet("issues comment", flag.ContinueOnError)
	body := fs.String("body", "", "comment text (plain text)")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if *body == "" {
		return fmt.Errorf("--body is required")
	}

	client, err := clientFromConfig()
	if err != nil {
		return err
	}
	_, comment, err := client.commentIssue(id, *body)
	if err != nil {
		return err
	}
	printJSON(os.Stdout, map[string]any{"id": comment.ID, "created_at": comment.CreatedAt})
	return nil
}
