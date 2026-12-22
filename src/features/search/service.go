// Package search finds files in the index: exact titles first, then
// prefixes, then names and paths, then full text. A result is shown only
// while its file is still eligible, and its excerpt only while the text it
// came from matches the bytes on disk.
package search

import (
	"html"
	"sort"
	"strings"
	"unicode"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

// Progress tells whether the index is being rebuilt, so results are marked
// as covering only part of the dossier.
type Progress interface {
	Scanning() bool
}

const (
	defaultLimit = 40
	maximumLimit = 200

	snippetTokens   = 14
	markOpen        = "\x01"
	markClose       = "\x02"
	rankExact       = 0
	rankPrefix      = 1
	rankName        = 2
	rankText        = 3
	personalYes     = "yes"
	personalNo      = "no"
	maximumVariable = 900
)

// Filters narrow a search. Categories combine with AND; the values inside
// one category combine with OR.
type Filters struct {
	Projects []string `json:"projects"`
	Entities []string `json:"entities"`
	Tags     []string `json:"tags"`
	// Personal is "yes", "no" or empty for both.
	Personal string `json:"personal"`
	// Types are file categories: note, document, data, image, media,
	// code, archive, other.
	Types []string `json:"types"`
	// Folder limits results to a folder and what is under it.
	Folder string `json:"folder"`
}

// Empty reports whether no filter is set.
func (filters Filters) Empty() bool {
	return len(filters.Projects)+len(filters.Entities)+len(filters.Tags)+len(filters.Types) == 0 &&
		filters.Personal == "" && filters.Folder == ""
}

// Request is one search.
type Request struct {
	Query   string  `json:"query"`
	Filters Filters `json:"filters"`
	Limit   int     `json:"limit"`
}

// Companion is the other half of a PDF and its note.
type Companion struct {
	Path string         `json:"path"`
	Name string         `json:"name"`
	Type filetypes.Type `json:"type"`
}

// Result is one found file.
type Result struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// Title is the first heading of a note, or the file name.
	Title      string `json:"title"`
	ParentPath string `json:"parentPath"`
	// Excerpt is one matching passage as safe HTML, with the match marked.
	Excerpt string         `json:"excerpt"`
	Type    filetypes.Type `json:"type"`
	// Companion is set when a PDF and its note are one result.
	Companion    *Companion `json:"companion"`
	ProjectName  string     `json:"projectName"`
	ProjectColor string     `json:"projectColor"`
}

// Response is the answer to a search.
type Response struct {
	Query   string   `json:"query"`
	Results []Result `json:"results"`
	// Total is the number of matches before the limit.
	Total int `json:"total"`
	// Partial tells the index is being rebuilt: coverage is incomplete.
	Partial bool `json:"partial"`
	// Sequence names the dossier the results belong to.
	Sequence uint64 `json:"sequence"`
}

// FacetOption is one value a filter offers.
type FacetOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Color string `json:"color"`
}

// Facets are the values the filters offer.
type Facets struct {
	Projects []FacetOption `json:"projects"`
	Entities []FacetOption `json:"entities"`
	Tags     []FacetOption `json:"tags"`
	Types    []FacetOption `json:"types"`
}

// Service is bound to the frontend as Search.
type Service struct {
	holder   *session.Holder
	progress Progress
}

// NewService returns the search service.
func NewService(holder *session.Holder, progress Progress) *Service {
	return &Service{holder: holder, progress: progress}
}

var categoryLabels = map[filetypes.Category]string{
	filetypes.CategoryNote: "Notes", filetypes.CategoryDocument: "Documents", filetypes.CategoryData: "Data",
	filetypes.CategoryImage: "Images", filetypes.CategoryMedia: "Audio and video", filetypes.CategoryCode: "Code",
	filetypes.CategoryArchive: "Archives", filetypes.CategoryOther: "Other",
}

// Facets returns the projects, entities, tags and file types to filter on.
func (service *Service) Facets() (Facets, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Facets{}, err
	}
	facets := Facets{Projects: []FacetOption{}, Entities: []FacetOption{}, Tags: []FacetOption{}, Types: []FacetOption{}}
	queries := []struct {
		target *[]FacetOption
		query  string
	}{
		{&facets.Projects, `SELECT p.id, p.display_name, COALESCE(p.color, c.color, '` + domain.DefaultProjectColor + `')
			FROM projects p LEFT JOIN entities c ON c.id = p.entity_id WHERE p.state = 'enrolled' ORDER BY p.display_name COLLATE NOCASE`},
		{&facets.Entities, `SELECT id, name, color FROM entities ORDER BY archived_at IS NOT NULL, name_key`},
		{&facets.Tags, `SELECT id, label, color FROM tags ORDER BY key`},
	}
	for _, facet := range queries {
		rows, err := current.Catalog.Query(facet.query)
		if err != nil {
			return facets, err
		}
		for rows.Next() {
			var option FacetOption
			if err := rows.Scan(&option.ID, &option.Label, &option.Color); err != nil {
				rows.Close()
				return facets, err
			}
			*facet.target = append(*facet.target, option)
		}
		rows.Close()
	}
	for _, category := range filetypes.Categories() {
		facets.Types = append(facets.Types, FacetOption{ID: string(category), Label: categoryLabels[category]})
	}
	return facets, nil
}

// candidate is a file that may be a result.
type candidate struct {
	identifier int64
	path       string
	name       string
	title      string
	md5        string
	mtime      int64
	projectID  string
	rank       int
	score      float64

	sourceMD5 string
}

// Search runs a query with its filters. An empty query lists the files the
// filters select, most recently changed first.
func (service *Service) Search(request Request) (Response, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Response{}, err
	}
	response := Response{Query: request.Query, Results: []Result{}, Sequence: current.Sequence,
		Partial: service.progress != nil && service.progress.Scanning()}
	limit := request.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maximumLimit)
	needle := pathkeys.NameKey(request.Query)

	candidates := map[int64]*candidate{}
	if needle == "" {
		if err := recentCandidates(current, candidates); err != nil {
			return response, err
		}
	} else {
		if err := nameCandidates(current, needle, candidates); err != nil {
			return response, err
		}
		textCandidates(current, request.Query, candidates)
	}
	if len(candidates) == 0 {
		return response, nil
	}
	if err := loadRows(current, candidates); err != nil {
		return response, err
	}
	scope, err := loadScope(current)
	if err != nil {
		return response, err
	}
	fileTags := loadFileTags(current, candidates)
	rules := current.Rules()
	var kept []*candidate
	for _, found := range candidates {
		if found.path == "" || !rules.Indexed(found.path, false) {
			continue
		}
		if !matches(current, request.Filters, found, scope, fileTags[found.identifier]) {
			continue
		}
		if needle != "" {
			found.rank = min(found.rank, nameRank(needle, found))
		}
		kept = append(kept, found)
	}
	sort.Slice(kept, func(first, second int) bool {
		left, right := kept[first], kept[second]
		if needle == "" && left.mtime != right.mtime {
			return left.mtime > right.mtime
		}
		if left.rank != right.rank {
			return left.rank < right.rank
		}
		if left.score != right.score {
			return left.score < right.score
		}
		return pathkeys.Compare(left.path, right.path) < 0
	})
	pairs := loadPairs(current)
	used := map[int64]bool{}
	byID := map[int64]*candidate{}
	for _, found := range kept {
		byID[found.identifier] = found
	}
	for _, found := range kept {
		if used[found.identifier] {
			continue
		}
		used[found.identifier] = true
		response.Total++
		if partner, paired := pairs[found.identifier]; paired {
			used[partner] = true
		}
		if len(response.Results) >= limit {
			continue
		}
		result := Result{
			Path: found.path, Name: found.name, Title: found.title, ParentPath: pathkeys.Parent(found.path),
			Type: filetypes.Detect(found.name, false),
		}
		if result.Title == "" {
			result.Title = found.name
		}
		// A snippet is shown only for the bytes it was extracted from.
		result.Excerpt = currentExcerpt(current, found, request.Query)
		if project, known := scope.projects[found.projectID]; known {
			result.ProjectName, result.ProjectColor = project.name, project.color
		}
		// A PDF and its note are one result with both open actions.
		if partner, paired := pairs[found.identifier]; paired {
			if other, loaded := service.partner(current, partner, byID); loaded != nil && rules.Indexed(loaded.path, false) {

				result.Companion = &Companion{Path: loaded.path, Name: loaded.name, Type: filetypes.Detect(loaded.name, false)}
				if result.Excerpt == "" && other {
					result.Excerpt = currentExcerpt(current, loaded, request.Query)
				}
			}
		}
		response.Results = append(response.Results, result)
	}
	return response, nil
}

// The text index and catalog may both predate an external save. Verify
// only excerpts that will actually be displayed, without hydrating files.
func currentExcerpt(current *session.Session, found *candidate, query string) string {
	if found.sourceMD5 == "" || found.sourceMD5 != found.md5 || !current.Rules().Indexed(found.path, false) {
		return ""
	}
	absolute, information, err := current.Locate(found.path)
	if err != nil || !information.Mode().IsRegular() || atomicfile.Dataless(information) {
		return ""
	}
	digest, err := atomicfile.MD5File(absolute)
	if err != nil || digest != found.md5 {
		return ""
	}
	var snippet string
	err = current.Index.QueryRow(`SELECT snippet(search_documents, 2, ?, ?, '…', ?)
		FROM search_documents WHERE rowid = ? AND source_md5 = ? AND search_documents MATCH ?`, markOpen, markClose, snippetTokens, found.identifier, digest, matchExpression(query)).Scan(&snippet)
	if err != nil {
		return ""
	}
	return safeExcerpt(snippet)
}

// partner returns the other half of a pair: from the matches when it
// matched too, from the index otherwise.
func (service *Service) partner(current *session.Session, identifier int64, matched map[int64]*candidate) (bool, *candidate) {
	if found, isMatch := matched[identifier]; isMatch {
		return true, found
	}
	loaded := &candidate{identifier: identifier}
	if err := current.Catalog.QueryRow(`SELECT path, name, md5 FROM files WHERE id = ?`, identifier).
		Scan(&loaded.path, &loaded.name, &loaded.md5); err != nil {
		return false, nil
	}
	return false, loaded
}

func nameRank(needle string, found *candidate) int {
	title := pathkeys.NameKey(found.title)
	name := pathkeys.NameKey(found.name)
	stem := pathkeys.NameKey(pathkeys.Stem(found.name))
	switch {
	case title == needle || stem == needle || name == needle:
		return rankExact
	case strings.HasPrefix(title, needle) || strings.HasPrefix(name, needle):
		return rankPrefix
	case strings.Contains(title, needle) || strings.Contains(pathkeys.NameKey(found.path), needle):
		return rankName
	}
	return rankText
}

// recentCandidates includes all files so filters run before the recency limit.
func recentCandidates(current *session.Session, candidates map[int64]*candidate) error {
	rows, err := current.Catalog.Query(`SELECT id FROM files`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var identifier int64
		if err := rows.Scan(&identifier); err != nil {
			return err
		}
		candidates[identifier] = &candidate{identifier: identifier, rank: rankText}
	}
	return rows.Err()
}

// nameCandidates finds files by title, name or path. It works from the
// catalog alone, so it keeps working while the search text is rebuilt.
func nameCandidates(current *session.Session, needle string, candidates map[int64]*candidate) error {
	pattern := "%" + escapeLike(needle) + "%"
	rows, err := current.Catalog.Query(`SELECT id FROM files WHERE name_key LIKE ?1 ESCAPE '\' OR path_key LIKE ?1 ESCAPE '\'
		OR lower(title) LIKE ?1 ESCAPE '\' `, pattern)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var identifier int64
		if err := rows.Scan(&identifier); err != nil {
			return err
		}
		candidates[identifier] = &candidate{identifier: identifier, rank: rankName}
	}
	return rows.Err()
}

// textCandidates scores full-text matches before filtering and limiting. A query the
// text index cannot parse simply adds nothing.
func textCandidates(current *session.Session, query string, candidates map[int64]*candidate) {
	expression := matchExpression(query)
	if expression == "" {
		return
	}
	rows, err := current.Index.Query(`SELECT rowid, bm25(search_documents, 10.0, 4.0, 1.0), source_md5
		FROM search_documents WHERE search_documents MATCH ?`, expression)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var identifier int64
		var sourceMD5 string
		var score float64
		if err := rows.Scan(&identifier, &score, &sourceMD5); err != nil {
			return
		}
		found, exists := candidates[identifier]
		if !exists {
			found = &candidate{identifier: identifier, rank: rankText}
			candidates[identifier] = found
		}
		found.score, found.sourceMD5 = score, sourceMD5
	}
}

// matchExpression turns what the user typed into a full-text expression:
// every word must match, the last one as a prefix.
func matchExpression(query string) string {
	words := strings.FieldsFunc(query, func(character rune) bool {
		return !unicode.IsLetter(character) && !unicode.IsDigit(character)
	})
	if len(words) == 0 {
		return ""
	}
	parts := make([]string, len(words))
	for index, word := range words {
		parts[index] = `"` + word + `"`
	}
	parts[len(parts)-1] += "*"
	return strings.Join(parts, " ")
}

// safeExcerpt escapes a snippet and turns its markers into mark elements.
func safeExcerpt(snippet string) string {
	escaped := html.EscapeString(strings.Join(strings.Fields(snippet), " "))
	escaped = strings.ReplaceAll(escaped, markOpen, "<mark>")
	return strings.ReplaceAll(escaped, markClose, "</mark>")
}

func escapeLike(text string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(text)
}

// loadRows fills the candidates from the index, in chunks.
func loadRows(current *session.Session, candidates map[int64]*candidate) error {
	identifiers := make([]any, 0, len(candidates))
	for identifier := range candidates {
		identifiers = append(identifiers, identifier)
	}
	for start := 0; start < len(identifiers); start += maximumVariable {
		chunk := identifiers[start:min(len(identifiers), start+maximumVariable)]
		rows, err := current.Catalog.Query(`SELECT f.id, f.path, f.name, f.title, f.md5, f.mtime_ns, COALESCE(fc.project_id, '')
			FROM files f LEFT JOIN folder_context fc ON fc.folder_id = f.folder_id
			WHERE f.id IN (`+placeholders(len(chunk))+`)`, chunk...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var identifier int64
			var path, name, title, md5, projectID string
			var mtime int64
			if err := rows.Scan(&identifier, &path, &name, &title, &md5, &mtime, &projectID); err != nil {
				rows.Close()
				return err
			}
			found := candidates[identifier]
			found.path, found.name, found.title, found.md5, found.mtime, found.projectID = path, name, title, md5, mtime, projectID
		}
		rows.Close()
	}
	return nil
}

func placeholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

type projectScope struct {
	name     string
	color    string
	entityID string
	personal bool
	tags     map[string]bool
}

// scope is what the filters need to know about projects.
type scope struct {
	projects map[string]projectScope
	// parents maps an entity to the one it belongs to.
	parents map[string]string
	// extra are the projects a file references besides the one that owns
	// its folder, such as a meeting routed to the central folder.
	extra map[int64][]string
}

func loadScope(current *session.Session) (scope, error) {
	loaded := scope{projects: map[string]projectScope{}, parents: map[string]string{}, extra: map[int64][]string{}}
	parentRows, err := current.Catalog.Query(`SELECT id, parent_id FROM entities WHERE parent_id IS NOT NULL`)
	if err != nil {
		return loaded, err
	}
	for parentRows.Next() {
		var entity, parent string
		if err := parentRows.Scan(&entity, &parent); err == nil {
			loaded.parents[entity] = parent
		}
	}
	parentRows.Close()
	rows, err := current.Catalog.Query(`SELECT p.id, p.display_name, COALESCE(p.color, c.color, '` + domain.DefaultProjectColor + `'),
		COALESCE(p.entity_id, ''), p.personal FROM projects p LEFT JOIN entities c ON c.id = p.entity_id`)
	if err != nil {
		return loaded, err
	}
	for rows.Next() {
		var identifier string
		project := projectScope{tags: map[string]bool{}}
		if err := rows.Scan(&identifier, &project.name, &project.color, &project.entityID, &project.personal); err != nil {
			rows.Close()
			return loaded, err
		}
		loaded.projects[identifier] = project
	}
	rows.Close()
	tagRows, err := current.Catalog.Query(`SELECT project_id, tag_id FROM project_tags`)
	if err != nil {
		return loaded, err
	}
	for tagRows.Next() {
		var projectID, tagID string
		if err := tagRows.Scan(&projectID, &tagID); err == nil {
			if project, known := loaded.projects[projectID]; known {
				project.tags[tagID] = true
			}
		}
	}
	tagRows.Close()
	referenceRows, err := current.Catalog.Query(`SELECT file_id, project_id FROM file_projects`)
	if err != nil {
		return loaded, err
	}
	for referenceRows.Next() {
		var fileID int64
		var projectID string
		if err := referenceRows.Scan(&fileID, &projectID); err == nil {
			loaded.extra[fileID] = append(loaded.extra[fileID], projectID)
		}
	}
	referenceRows.Close()
	return loaded, nil
}

func loadFileTags(current *session.Session, candidates map[int64]*candidate) map[int64]map[string]bool {
	tags := map[int64]map[string]bool{}
	rows, err := current.Catalog.Query(`SELECT file_id, tag_id FROM file_tags`)
	if err != nil {
		return tags
	}
	defer rows.Close()
	for rows.Next() {
		var fileID int64
		var tagID string
		if err := rows.Scan(&fileID, &tagID); err != nil {
			continue
		}
		if _, wanted := candidates[fileID]; !wanted {
			continue
		}
		if tags[fileID] == nil {
			tags[fileID] = map[string]bool{}
		}
		tags[fileID][tagID] = true
	}
	return tags
}

// loadPairs maps each side of a PDF and note pair to the other.
func loadPairs(current *session.Session) map[int64]int64 {
	pairs := map[int64]int64{}
	rows, err := current.Catalog.Query(`SELECT pdf_id, markdown_id FROM pdf_pairs WHERE markdown_id IS NOT NULL`)
	if err != nil {
		return pairs
	}
	defer rows.Close()
	for rows.Next() {
		var pdf, note int64
		if err := rows.Scan(&pdf, &note); err == nil {
			pairs[pdf], pairs[note] = note, pdf
		}
	}
	return pairs
}

// matches applies the filters: AND across categories, OR within one.
func matches(current *session.Session, filters Filters, found *candidate, loaded scope, fileTags map[string]bool) bool {
	if filters.Folder != "" && !pathkeys.Within(current.Key(found.path), current.Key(filters.Folder)) {
		return false
	}
	if len(filters.Types) > 0 && !contains(filters.Types, string(filetypes.Detect(found.name, false).Category)) {
		return false
	}
	projectIDs := loaded.extra[found.identifier]
	if found.projectID != "" {
		projectIDs = append([]string{found.projectID}, projectIDs...)
	}
	if len(filters.Projects) > 0 && !anyOf(projectIDs, func(identifier string) bool { return contains(filters.Projects, identifier) }) {
		return false
	}
	// An entity stands for the entities inside it too.
	if len(filters.Entities) > 0 && !anyOf(projectIDs, func(identifier string) bool {
		for entity, depth := loaded.projects[identifier].entityID, 0; entity != "" && depth < len(loaded.parents)+1; depth++ {
			if contains(filters.Entities, entity) {
				return true
			}
			entity = loaded.parents[entity]
		}
		return false
	}) {
		return false
	}
	if filters.Personal == personalYes || filters.Personal == personalNo {
		wanted := filters.Personal == personalYes
		personal := anyOf(projectIDs, func(identifier string) bool { return loaded.projects[identifier].personal })
		if personal != wanted {
			return false
		}
	}
	if len(filters.Tags) > 0 {
		tagged := false
		for _, tagID := range filters.Tags {
			if fileTags[tagID] || anyOf(projectIDs, func(identifier string) bool { return loaded.projects[identifier].tags[tagID] }) {
				tagged = true
				break
			}
		}
		if !tagged {
			return false
		}
	}
	return true
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func anyOf(values []string, test func(string) bool) bool {
	for _, value := range values {
		if test(value) {
			return true
		}
	}
	return false
}
