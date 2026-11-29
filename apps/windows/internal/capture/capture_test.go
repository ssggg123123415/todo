package capture

import (
	"strings"
	"testing"
	"time"
)

func fixedNow() time.Time {
	location := time.FixedZone("CST", 8*3600)
	return time.Date(2026, 11, 28, 10, 0, 0, 0, location)
}

func TestParseTaskComplete(t *testing.T) {
	result, err := Parse("明天 19:00 交作业 !高", fixedNow(), fixedNow().Location())
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if !result.Complete {
		t.Fatalf("expected complete result: %+v", result)
	}
	fields, ok := result.Fields.(TaskFields)
	if !ok {
		t.Fatalf("unexpected fields type: %T", result.Fields)
	}
	if fields.Title != "交作业" {
		t.Fatalf("title = %q", fields.Title)
	}
	if fields.DueDate == nil || *fields.DueDate != "2026-11-29" {
		t.Fatalf("dueDate = %v", fields.DueDate)
	}
	if fields.DueTime == nil || *fields.DueTime != "19:00" {
		t.Fatalf("dueTime = %v", fields.DueTime)
	}
	if fields.Priority == nil || *fields.Priority != "high" {
		t.Fatalf("priority = %v", fields.Priority)
	}

	payload, ok := result.TaskPayload()
	if !ok {
		t.Fatal("TaskPayload() not available")
	}
	if payload.Title != "交作业" || payload.Priority != "high" || payload.DueDate == nil || payload.DueTime == nil {
		t.Fatalf("unexpected payload: %+v", payload)
	}
}

func TestParseTaskDefaultsToNonePriority(t *testing.T) {
	result, err := Parse("买牛奶", fixedNow(), fixedNow().Location())
	if err != nil || !result.Complete {
		t.Fatalf("Parse() = %+v, err=%v", result, err)
	}
	payload, ok := result.TaskPayload()
	if !ok || payload.Priority != "none" {
		t.Fatalf("payload = %+v, ok=%v", payload, ok)
	}
}

func TestParseProjectRequiresConfirmation(t *testing.T) {
	result, err := Parse("#课程 复习第三章", fixedNow(), fixedNow().Location())
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if result.Complete {
		t.Fatal("project capture should not be queued offline")
	}
	if len(result.Unresolved) != 1 || result.Unresolved[0] != "projectName" {
		t.Fatalf("unexpected unresolved: %+v", result.Unresolved)
	}
}

func TestParseAmbiguousPriority(t *testing.T) {
	result, err := Parse("写报告 !高 !低", fixedNow(), fixedNow().Location())
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if result.Complete || len(result.Ambiguous) == 0 || result.Ambiguous[0].Field != "priority" {
		t.Fatalf("expected priority ambiguity: %+v", result)
	}
}

func TestParseTimeWithoutDateIsAmbiguous(t *testing.T) {
	result, err := Parse("19:00 开会", fixedNow(), fixedNow().Location())
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if result.Complete {
		t.Fatal("time-only capture should stay draft")
	}
	found := false
	for _, item := range result.Ambiguous {
		if item.Field == "dueDate" && len(item.Options) == 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected dueDate ambiguity: %+v", result.Ambiguous)
	}
}

func TestParseFinanceAndHealthStayDraft(t *testing.T) {
	finance, err := Parse("支出 午饭 30", fixedNow(), fixedNow().Location())
	if err != nil {
		t.Fatalf("Parse(finance) error = %v", err)
	}
	if finance.Module != "finance" || finance.Complete {
		t.Fatalf("unexpected finance result: %+v", finance)
	}

	health, err := Parse("训练 跑步 30 分钟", fixedNow(), fixedNow().Location())
	if err != nil {
		t.Fatalf("Parse(health) error = %v", err)
	}
	if health.Module != "health" || health.Complete {
		t.Fatalf("unexpected health result: %+v", health)
	}
	if _, ok := health.Fields.(HealthFields); !ok {
		t.Fatalf("unexpected health fields: %T", health.Fields)
	}
}

func TestParseLimits(t *testing.T) {
	if _, err := Parse(strings.Repeat("字", MaxTextRunes+1), fixedNow(), fixedNow().Location()); err == nil {
		t.Fatal("expected text length error")
	}
	if _, err := Parse(strings.Repeat("字", MaxTitleRunes+1), fixedNow(), fixedNow().Location()); err == nil {
		t.Fatal("expected title length error")
	}
}

func TestIdentifiers(t *testing.T) {
	uuid, err := NewUUID()
	if err != nil || len(uuid) != 36 || strings.Count(uuid, "-") != 4 {
		t.Fatalf("NewUUID() = %q, err=%v", uuid, err)
	}
	tempID, err := NewTempID()
	if err != nil || !strings.HasPrefix(tempID, "tmp_") {
		t.Fatalf("NewTempID() = %q, err=%v", tempID, err)
	}
	batchID, err := NewBatchID()
	if err != nil || !strings.HasPrefix(batchID, "batch_") {
		t.Fatalf("NewBatchID() = %q, err=%v", batchID, err)
	}
}
