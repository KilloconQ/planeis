package main

import (
	"fmt"
	"html"
	"strconv"
	"strings"
)

type Project struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier"`
	Name       string `json:"name"`
}

type State struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Group string `json:"group"`
}

type Label struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Issue struct {
	ID          string   `json:"id"`
	SequenceID  int      `json:"sequence_id"`
	Name        string   `json:"name"`
	Description string   `json:"description_html,omitempty"`
	Priority    string   `json:"priority"`
	State       *State   `json:"state,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	Parent      string   `json:"parent,omitempty"`
}

type Comment struct {
	ID          string `json:"id"`
	CommentHTML string `json:"comment_html"`
	CreatedAt   string `json:"created_at"`
}

type IssueLink struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

type page[T any] struct {
	Results    []T    `json:"results"`
	NextCursor string `json:"next_cursor"`
}

// maxPages caps pagination fan-out.
// ponytail: 10 pages * 100/page = 1000 items; raise if a project outgrows that.
const maxPages = 10

func paginateGeneric[T any](c *Client, basePath string, dst *[]T) error {
	cursor := ""
	for i := 0; i < maxPages; i++ {
		path := basePath
		if cursor != "" {
			sep := "?"
			if strings.Contains(path, "?") {
				sep = "&"
			}
			path += sep + "cursor=" + cursor
		}
		var p page[T]
		if err := c.do("GET", path, nil, &p); err != nil {
			return err
		}
		*dst = append(*dst, p.Results...)
		if p.NextCursor == "" || p.NextCursor == cursor || len(p.Results) == 0 {
			break
		}
		cursor = p.NextCursor
	}
	return nil
}

func (c *Client) paginate(basePath string, dst any) error {
	switch d := dst.(type) {
	case *[]Project:
		return paginateGeneric(c, basePath, d)
	case *[]State:
		return paginateGeneric(c, basePath, d)
	case *[]Label:
		return paginateGeneric(c, basePath, d)
	case *[]Issue:
		return paginateGeneric(c, basePath, d)
	case *[]Comment:
		return paginateGeneric(c, basePath, d)
	case *[]IssueLink:
		return paginateGeneric(c, basePath, d)
	default:
		return fmt.Errorf("unsupported list type %T", dst)
	}
}

func (c *Client) listProjects() ([]Project, error) {
	var out []Project
	err := c.paginate("/projects/", &out)
	return out, err
}

// resolveProject finds a project by identifier (exact, case-insensitive) or
// by a case-insensitive substring match on its name.
func (c *Client) resolveProject(ref string) (Project, error) {
	projects, err := c.listProjects()
	if err != nil {
		return Project{}, err
	}
	ref = strings.TrimSpace(ref)
	lref := strings.ToLower(ref)

	for _, p := range projects {
		if strings.EqualFold(p.Identifier, ref) || p.ID == ref {
			return p, nil
		}
	}
	var matches []Project
	for _, p := range projects {
		if strings.Contains(strings.ToLower(p.Name), lref) {
			matches = append(matches, p)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		names := make([]string, len(matches))
		for i, m := range matches {
			names[i] = fmt.Sprintf("%s (%s)", m.Identifier, m.Name)
		}
		return Project{}, fmt.Errorf("ambiguous project %q, matches: %s", ref, strings.Join(names, ", "))
	}
	return Project{}, fmt.Errorf("no project found matching %q", ref)
}

func (c *Client) listStates(projectID string) ([]State, error) {
	var out []State
	err := c.paginate(fmt.Sprintf("/projects/%s/states/", projectID), &out)
	return out, err
}

func (c *Client) resolveState(projectID, name string) (State, error) {
	states, err := c.listStates(projectID)
	if err != nil {
		return State{}, err
	}
	for _, s := range states {
		if strings.EqualFold(s.Name, name) {
			return s, nil
		}
	}
	names := make([]string, len(states))
	for i, s := range states {
		names[i] = s.Name
	}
	return State{}, fmt.Errorf("no state named %q, available: %s", name, strings.Join(names, ", "))
}

func (c *Client) listLabels(projectID string) ([]Label, error) {
	var out []Label
	err := c.paginate(fmt.Sprintf("/projects/%s/labels/", projectID), &out)
	return out, err
}

// resolveLabels turns comma-separated label names into Plane label UUIDs.
func (c *Client) resolveLabels(projectID string, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	labels, err := c.listLabels(projectID)
	if err != nil {
		return nil, err
	}
	byName := map[string]string{}
	for _, l := range labels {
		byName[strings.ToLower(l.Name)] = l.ID
	}
	var ids []string
	var missing []string
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if id, ok := byName[strings.ToLower(n)]; ok {
			ids = append(ids, id)
		} else {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("unknown label(s): %s (run: planeis labels list --project %s)", strings.Join(missing, ", "), projectID)
	}
	return ids, nil
}

// parseHumanID splits "PROJ-42" into ("PROJ", 42).
func parseHumanID(id string) (string, int, error) {
	idx := strings.LastIndex(id, "-")
	if idx <= 0 || idx == len(id)-1 {
		return "", 0, fmt.Errorf("invalid issue id %q, expected format PROJECT-123", id)
	}
	seq, err := strconv.Atoi(id[idx+1:])
	if err != nil {
		return "", 0, fmt.Errorf("invalid issue id %q, expected format PROJECT-123", id)
	}
	return id[:idx], seq, nil
}

// resolveIssue turns a human id like "PROJ-42" into its project and Plane UUID.
// ponytail: no server-side filter by sequence_id is documented, so this pages
// through the project's work items looking for a match (capped by maxPages).
func (c *Client) resolveIssue(humanID string) (Project, Issue, error) {
	identifier, seq, err := parseHumanID(humanID)
	if err != nil {
		return Project{}, Issue{}, err
	}
	project, err := c.resolveProject(identifier)
	if err != nil {
		return Project{}, Issue{}, err
	}
	var items []Issue
	if err := c.paginate(fmt.Sprintf("/projects/%s/work-items/?order_by=-sequence_id", project.ID), &items); err != nil {
		return Project{}, Issue{}, err
	}
	for _, it := range items {
		if it.SequenceID == seq {
			return project, it, nil
		}
	}
	return Project{}, Issue{}, fmt.Errorf("issue %s not found in project %s (searched %d items)", humanID, project.Identifier, len(items))
}

func toHTML(text string) string {
	if text == "" {
		return ""
	}
	escaped := html.EscapeString(text)
	return "<p>" + strings.ReplaceAll(escaped, "\n", "<br>") + "</p>"
}

func buildIssueURL(cfg Config, projectIdentifier string, seq int) string {
	return fmt.Sprintf("%s/%s/browse/%s-%d", cfg.BaseURL, cfg.Workspace, projectIdentifier, seq)
}

type createIssueParams struct {
	Title       string
	ProjectRef  string
	Description string
	LabelNames  []string
	Priority    string
	Parent      string // human id, e.g. "PROJ-1"
}

func (c *Client) createIssue(p createIssueParams) (Project, Issue, error) {
	project, err := c.resolveProject(p.ProjectRef)
	if err != nil {
		return Project{}, Issue{}, err
	}
	labelIDs, err := c.resolveLabels(project.ID, p.LabelNames)
	if err != nil {
		return Project{}, Issue{}, err
	}

	body := map[string]any{"name": p.Title}
	if p.Description != "" {
		body["description_html"] = toHTML(p.Description)
	}
	if p.Priority != "" {
		body["priority"] = p.Priority
	}
	if len(labelIDs) > 0 {
		body["labels"] = labelIDs
	}
	if p.Parent != "" {
		_, parentIssue, err := c.resolveIssue(p.Parent)
		if err != nil {
			return Project{}, Issue{}, fmt.Errorf("resolving --parent: %w", err)
		}
		body["parent"] = parentIssue.ID
	}

	var created Issue
	if err := c.do("POST", fmt.Sprintf("/projects/%s/work-items/", project.ID), body, &created); err != nil {
		return Project{}, Issue{}, err
	}
	return project, created, nil
}

func (c *Client) readIssue(humanID string, withComments, withLinks bool) (Project, Issue, []Comment, []IssueLink, error) {
	project, issue, err := c.resolveIssue(humanID)
	if err != nil {
		return Project{}, Issue{}, nil, nil, err
	}
	var full Issue
	if err := c.do("GET", fmt.Sprintf("/projects/%s/work-items/%s/", project.ID, issue.ID), nil, &full); err != nil {
		return Project{}, Issue{}, nil, nil, err
	}
	full.SequenceID = issue.SequenceID

	var comments []Comment
	if withComments {
		if err := c.paginate(fmt.Sprintf("/projects/%s/work-items/%s/comments/", project.ID, issue.ID), &comments); err != nil {
			return Project{}, Issue{}, nil, nil, err
		}
	}
	var links []IssueLink
	if withLinks {
		// ponytail: path inferred from Plane's create-issue-link tool naming, not
		// from a published "list links" doc page — verify against your instance.
		if err := c.paginate(fmt.Sprintf("/projects/%s/issues/%s/links/", project.ID, issue.ID), &links); err != nil {
			return Project{}, Issue{}, nil, nil, err
		}
	}
	return project, full, comments, links, nil
}

func (c *Client) updateIssueStatus(humanID, statusName string) (Project, Issue, error) {
	project, issue, err := c.resolveIssue(humanID)
	if err != nil {
		return Project{}, Issue{}, err
	}
	state, err := c.resolveState(project.ID, statusName)
	if err != nil {
		return Project{}, Issue{}, err
	}
	var updated Issue
	body := map[string]any{"state": state.ID}
	if err := c.do("PATCH", fmt.Sprintf("/projects/%s/work-items/%s/", project.ID, issue.ID), body, &updated); err != nil {
		return Project{}, Issue{}, err
	}
	updated.SequenceID = issue.SequenceID
	return project, updated, nil
}

func (c *Client) commentIssue(humanID, body string) (Project, Comment, error) {
	project, issue, err := c.resolveIssue(humanID)
	if err != nil {
		return Project{}, Comment{}, err
	}
	var created Comment
	reqBody := map[string]any{"comment_html": toHTML(body)}
	if err := c.do("POST", fmt.Sprintf("/projects/%s/work-items/%s/comments/", project.ID, issue.ID), reqBody, &created); err != nil {
		return Project{}, Comment{}, err
	}
	return project, created, nil
}
