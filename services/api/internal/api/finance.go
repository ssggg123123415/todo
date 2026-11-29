package api

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"todo/api/internal/store"
)

type ledgerCreateRequest struct {
	Type        string  `json:"type"`
	AmountCents int64   `json:"amountCents"`
	Content     string  `json:"content"`
	Category    *string `json:"category"`
	OccurredAt  string  `json:"occurredAt"`
	Note        *string `json:"note"`
}

type ledgerUpdateRequest struct {
	Version     int               `json:"version"`
	Type        optional[string]  `json:"type"`
	AmountCents optional[int64]   `json:"amountCents"`
	Content     optional[string]  `json:"content"`
	Category    optional[*string] `json:"category"`
	OccurredAt  optional[string]  `json:"occurredAt"`
	Note        optional[*string] `json:"note"`
}

type ledgerWriteResponse struct {
	store.LedgerEntry
	Aggregate store.FinanceAggregate `json:"aggregate"`
}

type financeConfigResponse struct {
	InitialBalanceCents *int64                 `json:"initialBalanceCents"`
	Aggregate           store.FinanceAggregate `json:"aggregate"`
}

type budgetWriteResponse struct {
	store.Budget
	Aggregate store.FinanceAggregate `json:"aggregate"`
}

func (s *Server) handleListLedger(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authorizeModule(r, "finance")
	if apiErr != nil {
		return apiErr
	}
	query := r.URL.Query()
	limit, apiErr := parseLimit(query.Get("limit"))
	if apiErr != nil {
		return apiErr
	}
	offset, apiErr := parseOffset(query.Get("cursor"))
	if apiErr != nil {
		return apiErr
	}
	if apiErr := validateDateParam(query.Get("from"), "from"); apiErr != nil {
		return apiErr
	}
	if apiErr := validateDateParam(query.Get("to"), "to"); apiErr != nil {
		return apiErr
	}
	if from, to := query.Get("from"), query.Get("to"); from != "" && to != "" {
		if from > to {
			return validationError("to", "to must not be earlier than from")
		}
	}

	filter := store.LedgerListQuery{Limit: limit + 1, Offset: offset}
	_, location, apiErr := ownerClock(session)
	if apiErr != nil {
		return apiErr
	}
	if from, to := query.Get("from"), query.Get("to"); from != "" && to != "" {
		fromValue, toValue, apiErr := rangeBounds(from, to, location)
		if apiErr != nil {
			return apiErr
		}
		filter.From = &fromValue
		filter.To = &toValue
	} else if from != "" {
		fromValue, _, _ := dayBounds(from, location)
		filter.From = &fromValue
	} else if to != "" {
		_, toValue, _ := dayBounds(to, location)
		filter.To = &toValue
	}

	if raw := query.Get("type"); raw != "" {
		if raw != "income" && raw != "expense" {
			return validationError("type", "type must be income or expense")
		}
		filter.Type = &raw
	}
	if raw := query.Get("category"); raw != "" {
		filter.Category = &raw
	}

	items, err := s.store.ListLedger(r.Context(), filter)
	if err != nil {
		return s.internal(err)
	}
	var nextCursor *string
	if len(items) > limit {
		items = items[:limit]
		cursor := encodeCursor(offset + limit)
		nextCursor = &cursor
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"items": items, "nextCursor": nextCursor})
	return nil
}

func (s *Server) handleCreateLedger(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authorizeModule(r, "finance")
	if apiErr != nil {
		return apiErr
	}
	var request ledgerCreateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	input, apiErr := s.validateLedgerInput(request.Type, request.AmountCents, request.Content,
		request.Category, request.OccurredAt, request.Note)
	if apiErr != nil {
		return apiErr
	}
	input.Source, input.CredentialID, input.CredentialName = s.writeSource(r)
	entry, err := s.store.CreateLedger(r.Context(), input, s.now())
	if err != nil {
		return s.internal(err)
	}
	aggregate, apiErr := s.financeAggregate(r, session)
	if apiErr != nil {
		return apiErr
	}
	writeJSON(w, s.logger, http.StatusCreated, ledgerWriteResponse{LedgerEntry: entry, Aggregate: aggregate})
	return nil
}

func (s *Server) handleGetLedger(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "finance"); apiErr != nil {
		return apiErr
	}
	entry, err := s.store.GetLedger(r.Context(), r.PathValue("entryId"))
	if errors.Is(err, store.ErrNotFound) {
		return notFound()
	}
	if err != nil {
		return s.internal(err)
	}
	if entry.DeletedAt != nil {
		return gone()
	}
	writeJSON(w, s.logger, http.StatusOK, entry)
	return nil
}

func (s *Server) handleUpdateLedger(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authorizeModule(r, "finance")
	if apiErr != nil {
		return apiErr
	}
	var request ledgerUpdateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := requireVersionField(request.Version); apiErr != nil {
		return apiErr
	}

	current, err := s.store.GetLedger(r.Context(), r.PathValue("entryId"))
	if errors.Is(err, store.ErrNotFound) {
		return notFound()
	}
	if err != nil {
		return s.internal(err)
	}
	if current.DeletedAt != nil {
		return gone()
	}
	if current.Version != request.Version {
		writeConflict(w, s.logger, current, ledgerClientRecord(request), ledgerConflictFields(current, request))
		return nil
	}

	entryType := current.Type
	if request.Type.Set {
		if request.Type.Value != "income" && request.Type.Value != "expense" {
			return validationError("type", "type must be income or expense")
		}
		entryType = request.Type.Value
	}
	amount := current.AmountCents
	if request.AmountCents.Set {
		if request.AmountCents.Value < 1 || request.AmountCents.Value > 99999999999 {
			return validationError("amountCents", "amountCents must be between 1 and 99999999999")
		}
		amount = request.AmountCents.Value
	}
	content := current.Content
	if request.Content.Set {
		normalized, apiErr := normalizeLedgerContent(request.Content.Value)
		if apiErr != nil {
			return apiErr
		}
		content = normalized
	}
	category := current.Category
	if request.Category.Set {
		normalized, apiErr := normalizeCategory(request.Category.Value)
		if apiErr != nil {
			return apiErr
		}
		category = normalized
	}
	occurredAt := current.OccurredAt
	if request.OccurredAt.Set {
		normalized, apiErr := normalizeDateTime(request.OccurredAt.Value, "occurredAt", s.now())
		if apiErr != nil {
			return apiErr
		}
		occurredAt = normalized
	}
	note := current.Note
	if request.Note.Set {
		if apiErr := validateLongNote(request.Note.Value); apiErr != nil {
			return apiErr
		}
		note = request.Note.Value
	}

	source, credentialID, credentialName := s.writeSource(r)
	updated, err := s.store.UpdateLedger(r.Context(), current.ID, request.Version, store.LedgerInput{
		Type:           entryType,
		AmountCents:    amount,
		Content:        content,
		Category:       category,
		OccurredAt:     occurredAt,
		Note:           note,
		Source:         source,
		CredentialID:   credentialID,
		CredentialName: credentialName,
	}, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, updated, ledgerClientRecord(request), ledgerConflictFields(updated, request))
		return nil
	case err != nil:
		return s.internal(err)
	}
	aggregate, apiErr := s.financeAggregate(r, session)
	if apiErr != nil {
		return apiErr
	}
	writeJSON(w, s.logger, http.StatusOK, ledgerWriteResponse{LedgerEntry: updated, Aggregate: aggregate})
	return nil
}

func (s *Server) handleDeleteLedger(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "finance"); apiErr != nil {
		return apiErr
	}
	version, apiErr := parseVersionQuery(r)
	if apiErr != nil {
		return apiErr
	}
	entry, err := s.store.DeleteLedger(r.Context(), r.PathValue("entryId"), version, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, entry, map[string]any{"id": entry.ID, "version": version}, []string{"version"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleGetFinanceConfig(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "finance"); apiErr != nil {
		return apiErr
	}
	initial, err := s.store.GetFinanceConfig(r.Context())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"initialBalanceCents": initial})
	return nil
}

func (s *Server) handlePutFinanceConfig(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authorizeModule(r, "finance")
	if apiErr != nil {
		return apiErr
	}
	var request struct {
		InitialBalanceCents optional[*int64] `json:"initialBalanceCents"`
	}
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if !request.InitialBalanceCents.Set {
		return validationError("initialBalanceCents", "initialBalanceCents is required")
	}
	initial := request.InitialBalanceCents.Value
	if initial != nil && (*initial < -99999999999 || *initial > 99999999999) {
		return validationError("initialBalanceCents", "initialBalanceCents is out of range")
	}
	if err := s.store.PutFinanceConfig(r.Context(), initial, s.now()); err != nil {
		return s.internal(err)
	}
	aggregate, apiErr := s.financeAggregate(r, session)
	if apiErr != nil {
		return apiErr
	}
	writeJSON(w, s.logger, http.StatusOK, financeConfigResponse{
		InitialBalanceCents: initial,
		Aggregate:           aggregate,
	})
	return nil
}

func (s *Server) handleGetBudget(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "finance"); apiErr != nil {
		return apiErr
	}
	budget, err := s.store.GetBudget(r.Context())
	if err != nil {
		return s.internal(err)
	}
	if budget == nil {
		writeJSON(w, s.logger, http.StatusOK, nil)
		return nil
	}
	writeJSON(w, s.logger, http.StatusOK, budget)
	return nil
}

func (s *Server) handlePutBudget(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authorizeModule(r, "finance")
	if apiErr != nil {
		return apiErr
	}
	var request struct {
		AmountCents int64            `json:"amountCents"`
		StartDate   string           `json:"startDate"`
		EndDate     string           `json:"endDate"`
		BaseVersion optional[*int64] `json:"baseVersion"`
	}
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if request.AmountCents < 1 || request.AmountCents > 99999999999 {
		return validationError("amountCents", "amountCents must be between 1 and 99999999999")
	}
	if apiErr := validateDate(request.StartDate, "startDate"); apiErr != nil {
		return apiErr
	}
	if apiErr := validateDate(request.EndDate, "endDate"); apiErr != nil {
		return apiErr
	}
	if request.EndDate < request.StartDate {
		return validationError("endDate", "endDate must not be earlier than startDate")
	}

	var baseVersion *int
	if request.BaseVersion.Set && request.BaseVersion.Value != nil {
		if *request.BaseVersion.Value < 1 {
			return validationError("baseVersion", "baseVersion must be a positive integer")
		}
		value := int(*request.BaseVersion.Value)
		baseVersion = &value
	}

	budget, err := s.store.PutBudget(r.Context(), request.AmountCents, request.StartDate,
		request.EndDate, baseVersion, s.now())
	switch {
	case errors.Is(err, store.ErrVersionConflict):
		var clientBase any
		if request.BaseVersion.Set {
			clientBase = request.BaseVersion.Value
		}
		writeConflict(w, s.logger, budget, map[string]any{
			"amountCents": request.AmountCents,
			"startDate":   request.StartDate,
			"endDate":     request.EndDate,
			"baseVersion": clientBase,
		}, []string{"baseVersion"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	aggregate, apiErr := s.financeAggregate(r, session)
	if apiErr != nil {
		return apiErr
	}
	writeJSON(w, s.logger, http.StatusOK, budgetWriteResponse{Budget: *budget, Aggregate: aggregate})
	return nil
}

func (s *Server) handleFinanceSummary(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authorizeModule(r, "finance")
	if apiErr != nil {
		return apiErr
	}
	aggregate, apiErr := s.financeAggregate(r, session)
	if apiErr != nil {
		return apiErr
	}
	writeJSON(w, s.logger, http.StatusOK, aggregate)
	return nil
}

func (s *Server) financeAggregate(r *http.Request, session store.Session) (store.FinanceAggregate, *apiError) {
	now, location, apiErr := ownerClock(session)
	if apiErr != nil {
		return store.FinanceAggregate{}, apiErr
	}
	aggregate, err := s.store.FinanceAggregate(r.Context(), now.Format("2006-01-02"), location)
	if err != nil {
		return store.FinanceAggregate{}, s.internal(err)
	}
	return aggregate, nil
}

func (s *Server) validateLedgerInput(entryType string, amount int64, content string, category *string, occurredAt string, note *string) (store.LedgerInput, *apiError) {
	if entryType != "income" && entryType != "expense" {
		return store.LedgerInput{}, validationError("type", "type must be income or expense")
	}
	if amount < 1 || amount > 99999999999 {
		return store.LedgerInput{}, validationError("amountCents", "amountCents must be between 1 and 99999999999")
	}
	normalizedContent, apiErr := normalizeLedgerContent(content)
	if apiErr != nil {
		return store.LedgerInput{}, apiErr
	}
	normalizedCategory, apiErr := normalizeCategory(category)
	if apiErr != nil {
		return store.LedgerInput{}, apiErr
	}
	normalizedOccurredAt, apiErr := normalizeDateTime(occurredAt, "occurredAt", s.now())
	if apiErr != nil {
		return store.LedgerInput{}, apiErr
	}
	if apiErr := validateLongNote(note); apiErr != nil {
		return store.LedgerInput{}, apiErr
	}
	return store.LedgerInput{
		Type:        entryType,
		AmountCents: amount,
		Content:     normalizedContent,
		Category:    normalizedCategory,
		OccurredAt:  normalizedOccurredAt,
		Note:        note,
		Source:      "web",
	}, nil
}

func normalizeLedgerContent(raw string) (string, *apiError) {
	content := strings.TrimSpace(raw)
	if length := utf8.RuneCountInString(content); length < 1 || length > 200 {
		return "", validationError("content", "content must be 1-200 characters")
	}
	return content, nil
}

func normalizeCategory(category *string) (*string, *apiError) {
	if category == nil {
		return nil, nil
	}
	value := strings.TrimSpace(*category)
	if value == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(value) > 30 {
		return nil, validationError("category", "category must not exceed 30 characters")
	}
	return &value, nil
}

func validateLongNote(note *string) *apiError {
	if note != nil && utf8.RuneCountInString(strings.TrimSpace(*note)) > 2000 {
		return validationError("note", "note must not exceed 2000 characters")
	}
	return nil
}

func ledgerClientRecord(request ledgerUpdateRequest) map[string]any {
	record := map[string]any{"version": request.Version}
	if request.Type.Set {
		record["type"] = request.Type.Value
	}
	if request.AmountCents.Set {
		record["amountCents"] = request.AmountCents.Value
	}
	if request.Content.Set {
		record["content"] = request.Content.Value
	}
	if request.Category.Set {
		record["category"] = request.Category.Value
	}
	if request.OccurredAt.Set {
		record["occurredAt"] = request.OccurredAt.Value
	}
	if request.Note.Set {
		record["note"] = request.Note.Value
	}
	return record
}

func ledgerConflictFields(entry store.LedgerEntry, request ledgerUpdateRequest) []string {
	fields := []string{"version"}
	if request.Type.Set && request.Type.Value != entry.Type {
		fields = append(fields, "type")
	}
	if request.AmountCents.Set && request.AmountCents.Value != entry.AmountCents {
		fields = append(fields, "amountCents")
	}
	if request.Content.Set && request.Content.Value != entry.Content {
		fields = append(fields, "content")
	}
	if request.Category.Set && !equalStringPtr(request.Category.Value, entry.Category) {
		fields = append(fields, "category")
	}
	if request.OccurredAt.Set && request.OccurredAt.Value != entry.OccurredAt {
		fields = append(fields, "occurredAt")
	}
	if request.Note.Set && !equalStringPtr(request.Note.Value, entry.Note) {
		fields = append(fields, "note")
	}
	return fields
}
