// Package model holds the subset of the GitHub REST payloads gh-minutes uses.
package model

import (
	"regexp"
	"strings"
	"time"
)

// Repo is GET /repos/{owner}/{repo}.
type Repo struct {
	FullName      string    `json:"full_name"`
	Private       bool      `json:"private"`
	Visibility    string    `json:"visibility"`
	DefaultBranch string    `json:"default_branch"`
	PushedAt      time.Time `json:"pushed_at"`
	Archived      bool      `json:"archived"`
	Fork          bool      `json:"fork"`
}

// Billed reports whether the repo's hosted minutes count against the quota:
// GitHub-hosted runners are free for public repos.
func (r Repo) Billed() bool {
	return r.Private || r.Visibility == "private" || r.Visibility == "internal"
}

// User is the login part of an actor.
type User struct {
	Login string `json:"login"`
}

// Commit is the head_commit part of a run.
type Commit struct {
	Message string `json:"message"`
}

// Run is one workflow run (GET /repos/{o}/{r}/actions/runs).
type Run struct {
	ID              int64     `json:"id"`
	Name            string    `json:"name"`
	Path            string    `json:"path"`
	Event           string    `json:"event"`
	HeadBranch      string    `json:"head_branch"`
	Status          string    `json:"status"`
	Conclusion      string    `json:"conclusion"`
	RunAttempt      int       `json:"run_attempt"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	RunStartedAt    time.Time `json:"run_started_at"`
	Actor           User      `json:"actor"`
	TriggeringActor User      `json:"triggering_actor"`
	HeadCommit      *Commit   `json:"head_commit"`
}

// RunsPage is one page of the runs list.
type RunsPage struct {
	TotalCount int   `json:"total_count"`
	Runs       []Run `json:"workflow_runs"`
}

// Job is one job attempt (GET /repos/{o}/{r}/actions/runs/{id}/jobs?filter=all).
type Job struct {
	ID              int64     `json:"id"`
	RunID           int64     `json:"run_id"`
	RunAttempt      int       `json:"run_attempt"`
	Name            string    `json:"name"`
	WorkflowName    string    `json:"workflow_name"`
	Status          string    `json:"status"`
	Conclusion      string    `json:"conclusion"`
	StartedAt       time.Time `json:"started_at"`
	CompletedAt     time.Time `json:"completed_at"`
	Labels          []string  `json:"labels"`
	RunnerName      string    `json:"runner_name"`
	RunnerGroupName string    `json:"runner_group_name"`
}

// JobsPage is one page of the jobs list.
type JobsPage struct {
	TotalCount int   `json:"total_count"`
	Jobs       []Job `json:"jobs"`
}

// Content is GET /repos/{o}/{r}/contents/{path} for one file or a folder entry.
type Content struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Type     string `json:"type"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
}

// Dependabot is the bot login on runs it triggers.
const Dependabot = "dependabot[bot]"

// Trigger is the attribution bucket for a run: the event, except that runs
// Dependabot triggers are "dependabot", and Dependabot's own update jobs
// (event "dynamic") are "dependabot-updates".
func (r Run) Trigger() string {
	if r.IsDependabotUpdates() {
		return "dependabot-updates"
	}
	if r.TriggeringActor.Login == Dependabot || (r.TriggeringActor.Login == "" && r.Actor.Login == Dependabot) {
		return "dependabot"
	}
	return r.Event
}

// IsDependabotUpdates marks the version/security update jobs Dependabot runs
// on Actions. GitHub does not count them against included minutes.
func (r Run) IsDependabotUpdates() bool {
	return r.Event == "dynamic" && strings.HasPrefix(r.Path, "dynamic/dependabot/")
}

// End is when the run finished (updated_at is the last change of a completed run).
func (r Run) End() time.Time { return r.UpdatedAt }

// Start is when the run (this attempt) started.
func (r Run) Start() time.Time {
	if !r.RunStartedAt.IsZero() {
		return r.RunStartedAt
	}
	return r.CreatedAt
}

var matrixSuffix = regexp.MustCompile(`\s*\(.*\)$`)

// BaseName strips the " (matrix, values)" suffix GitHub adds to matrix legs.
func BaseName(jobName string) string { return matrixSuffix.ReplaceAllString(jobName, "") }
