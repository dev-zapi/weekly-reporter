package collect

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/dev-zapi/weekly-reporter/internal/api/jsstr"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

var ErrSyncScope = errors.New("collection source or branch scope is unavailable")

// ConfiguredSource is the projection exposed to the Agent. Configuration,
// credentials, local paths and provider URLs stay inside the collection domain.
type ConfiguredSource struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Status       *string  `json:"status"`
	ProjectScope string   `json:"projectScope"`
	BranchMode   string   `json:"branchMode"`
	Branches     []string `json:"branches"`
	CanSync      bool     `json:"canSync"`
}

type ConfiguredSourcePage struct {
	Sources   []ConfiguredSource `json:"sources"`
	NextAfter int64              `json:"nextAfter,omitempty"`
}

func ListConfiguredSources(ctx context.Context, queries *db.Queries, sourceType, status string, after int64, limit int) (ConfiguredSourcePage, error) {
	rows, err := queries.ListCollectSources(ctx)
	page := ConfiguredSourcePage{Sources: []ConfiguredSource{}}
	if err != nil {
		return page, err
	}
	for _, row := range rows {
		if row.ID <= after || sourceType != "" && sourceType != row.Type ||
			status != "" && (row.Status == nil || status != *row.Status) {
			continue
		}
		if len(page.Sources) == limit {
			page.NextAfter = page.Sources[len(page.Sources)-1].ID
			break
		}
		config, err := parseSourceConfig(row.Config)
		if err != nil {
			return page, err
		}
		record := sourceRecord{ID: row.ID, Type: row.Type, Name: row.Name, Config: config, Status: row.Status}
		page.Sources = append(page.Sources, configuredSource(record, row.ProjectScope))
	}
	return page, nil
}

func GetConfiguredSource(ctx context.Context, queries *db.Queries, id int64) (ConfiguredSource, error) {
	row, err := queries.GetCollectSourceForExecution(ctx, id)
	if err != nil {
		return ConfiguredSource{}, err
	}
	source, err := sourceRecordFromGet(row)
	if err != nil {
		return ConfiguredSource{}, err
	}
	return configuredSource(source, row.ProjectScope), nil
}

func configuredSource(source sourceRecord, projectScope string) ConfiguredSource {
	source = withMigratedBranches(source)
	mode := "configured"
	names := []string{}
	for _, branch := range normalizeBranches(source.Config[keyBranches]) {
		if strings.TrimSpace(branch.Name) != "" && !slices.Contains(names, branch.Name) {
			names = append(names, branch.Name)
		}
	}
	if len(names) == 0 {
		mode = "repository-default"
		if source.Type == "git-local" {
			mode = "all-local"
		}
	}
	return ConfiguredSource{
		ID: source.ID, Name: source.Name, Type: source.Type, Status: source.Status, ProjectScope: projectScope,
		BranchMode: mode, Branches: names, CanSync: isSyncable(source),
	}
}

func isSyncable(source sourceRecord) bool {
	return source.Status != nil && *source.Status == "enabled" && source.Config.hasAuthorEmail() && getAdapter(source.Type) != nil
}

func withMigratedBranches(source sourceRecord) sourceRecord {
	if source.Type == "git-local" {
		if migrated, changed := migrateLegacyPaths(source.Config); changed {
			source.Config = migrated
		}
	}
	return source
}

type ApprovedSource struct {
	SourceID      int64          `json:"sourceId"`
	ConfigVersion string         `json:"configVersion"`
	Branches      []ScopedBranch `json:"branches"`
}

type ScopedBranch struct {
	Name      string `json:"name"`
	CursorKey string `json:"cursorKey"`
}

type SyncSnapshot struct {
	Source      ConfiguredSource
	Checkpoints []*string
}

func ResolveSyncScope(ctx context.Context, queries *db.Queries, sourceID int64, selected []string) (ApprovedSource, error) {
	source, err := loadScopedSource(ctx, queries, sourceID)
	if err != nil {
		return ApprovedSource{}, err
	}
	record := configuredSource(source, "")
	candidates := make([]ScopedBranch, 0, len(record.Branches))
	switch record.BranchMode {
	case "all-local":
		repo := source.Config.stringValue(keyOwner)
		if err := assertLocalGitRepo(ctx, repo); err != nil {
			return ApprovedSource{}, fmt.Errorf("cannot read local branches for source #%d: %w", sourceID, ErrSyncScope)
		}
		output, err := runGit(ctx, repo, "for-each-ref", "--format=%(refname:lstrip=2)", "refs/heads")
		if err != nil {
			return ApprovedSource{}, fmt.Errorf("cannot read local branches for source #%d: %w", sourceID, ErrSyncScope)
		}
		names := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
		for _, name := range orderBranchesForAttribution(names, getCurrentBranch(ctx, repo)) {
			if name != "" {
				candidates = append(candidates, ScopedBranch{Name: name, CursorKey: name})
			}
		}
	case "repository-default":
		name, err := remoteDefaultBranch(ctx, source)
		if err != nil {
			return ApprovedSource{}, fmt.Errorf("cannot resolve the default branch for source #%d: %w", sourceID, ErrSyncScope)
		}
		candidates = append(candidates, ScopedBranch{Name: name})
	default:
		for _, name := range record.Branches {
			candidates = append(candidates, ScopedBranch{Name: name, CursorKey: name})
		}
	}

	branches := make([]ScopedBranch, 0, len(candidates))
	for _, branch := range candidates {
		if selected == nil || slices.Contains(selected, branch.Name) {
			branches = append(branches, branch)
		}
	}
	if len(branches) == 0 || selected != nil && len(branches) != len(selected) {
		return ApprovedSource{}, fmt.Errorf("select existing branches in the configured scope for source #%d: %w", sourceID, ErrSyncScope)
	}
	version, err := syncConfigVersion(source)
	return ApprovedSource{SourceID: sourceID, ConfigVersion: version, Branches: branches}, err
}

func SnapshotSyncScope(ctx context.Context, queries *db.Queries, scope ApprovedSource) (SyncSnapshot, error) {
	source, err := validatedScopedSource(ctx, queries, scope)
	if err != nil {
		return SyncSnapshot{}, err
	}
	record := configuredSource(source, "")
	cursors := syncCursors(source)
	snapshot := SyncSnapshot{Source: record, Checkpoints: make([]*string, 0, len(scope.Branches))}
	for _, branch := range scope.Branches {
		snapshot.Checkpoints = append(snapshot.Checkpoints, cursors[branch.CursorKey])
	}
	return snapshot, nil
}

func loadScopedSource(ctx context.Context, queries *db.Queries, sourceID int64) (sourceRecord, error) {
	row, err := queries.GetCollectSourceForExecution(ctx, sourceID)
	if err != nil {
		return sourceRecord{}, err
	}
	source, err := sourceRecordFromGet(row)
	if err != nil {
		return sourceRecord{}, err
	}
	if !isSyncable(source) {
		return sourceRecord{}, fmt.Errorf("source #%d is disabled, unavailable, or does not support sync: %w", sourceID, ErrSyncScope)
	}
	return withMigratedBranches(source), nil
}

func validatedScopedSource(ctx context.Context, queries *db.Queries, scope ApprovedSource) (sourceRecord, error) {
	source, err := loadScopedSource(ctx, queries, scope.SourceID)
	if err != nil {
		return sourceRecord{}, err
	}
	version, err := syncConfigVersion(source)
	if err != nil {
		return sourceRecord{}, err
	}
	if scope.ConfigVersion != version {
		return sourceRecord{}, fmt.Errorf("configuration changed for source #%d: %w", scope.SourceID, ErrSyncScope)
	}
	return source, nil
}

func syncConfigVersion(source sourceRecord) (string, error) {
	config := make(sourceConfig, len(source.Config))
	for key, value := range source.Config {
		if key != keyBranches && key != keyBranchCursors {
			config[key] = value
		}
	}
	if !isEmptyBranchConfig(source.Config[keyBranches]) {
		names := []string{}
		for _, branch := range normalizeBranches(source.Config[keyBranches]) {
			names = append(names, branch.Name)
		}
		config[keyBranches] = names
	}
	raw, err := json.Marshal(struct {
		Name   string
		Type   string
		Config sourceConfig
	}{source.Name, source.Type, config})
	return fmt.Sprintf("v1-sha256:%x", sha256.Sum256(raw)), err
}

func syncCursors(source sourceRecord) map[string]*string {
	cursors := make(map[string]*string)
	if source.Type == "git-local" && isEmptyBranchConfig(source.Config[keyBranches]) {
		for _, cursor := range parseBranchCursors(source.Config[keyBranchCursors]) {
			if _, seen := cursors[cursor.Name]; !seen {
				cursors[cursor.Name] = cursor.LastCommitTime
			}
		}
		return cursors
	}
	for _, branch := range normalizeBranches(source.Config[keyBranches]) {
		if _, seen := cursors[branch.Name]; !seen {
			cursors[branch.Name] = branch.LastCommitTime
		}
	}
	return cursors
}

func remoteDefaultBranch(ctx context.Context, source sourceRecord) (string, error) {
	owner, repo := source.Config.stringValue(keyOwner), source.Config.stringValue(keyRepo)
	token := source.Config.stringValue(keyToken)
	if repo == "" || token == "" {
		return "", ErrSyncScope
	}
	base := source.Config.stringValue(keyBaseURL)
	var endpoint string
	var headers map[string]string
	switch source.Type {
	case "git-remote-github":
		if base == "" {
			base = "https://api.github.com"
		}
		endpoint = fmt.Sprintf("%s/repos/%s/%s", base, owner, repo)
		headers = map[string]string{"Authorization": "Bearer " + token, "Accept": "application/vnd.github.v3+json", "User-Agent": "WeeklyReporter"}
	case "git-remote-gitlab":
		if base == "" {
			base = "https://gitlab.com/api/v4"
		}
		endpoint = base + "/projects/" + jsstr.EncodeURIComponent(owner+"/"+repo)
		headers = map[string]string{"PRIVATE-TOKEN": token, "Accept": "application/json"}
	default:
		return "", ErrSyncScope
	}
	body, status, err := fetchJSON(ctx, endpoint, headers)
	if err != nil || status != http.StatusOK {
		return "", ErrSyncScope
	}
	var repository struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.Unmarshal(body, &repository); err != nil || strings.TrimSpace(repository.DefaultBranch) == "" {
		return "", ErrSyncScope
	}
	return repository.DefaultBranch, nil
}
