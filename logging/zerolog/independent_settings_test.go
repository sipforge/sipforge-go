package zerolog_test

import (
	"bytes"
	"encoding/json"
	"testing"

	upstream "github.com/rs/zerolog"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/logging/zerolog"
)

func TestAdapterIgnoresUpstreamGlobalLevelAndFieldNames(t *testing.T) {
	originalLevel := upstream.GlobalLevel()
	originalTime, originalLevelName, originalMessage := upstream.TimestampFieldName, upstream.LevelFieldName, upstream.MessageFieldName
	t.Cleanup(func() {
		upstream.SetGlobalLevel(originalLevel)
		upstream.TimestampFieldName, upstream.LevelFieldName, upstream.MessageFieldName = originalTime, originalLevelName, originalMessage
	})

	upstream.SetGlobalLevel(upstream.Disabled)
	upstream.TimestampFieldName, upstream.LevelFieldName, upstream.MessageFieldName = "other-time", "other-severity", "other-message"
	var out bytes.Buffer
	backend := zerolog.Backend()
	sink, err := backend.NewLoggingSink(sipforge.LoggingConfig{
		Backend: backend, Level: sipforge.LogDebug, Output: &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	sink.Log(sipforge.LogDebug, "adapter-local threshold", sipforge.LogBool("complete", true))
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("record %q: %v", out.String(), err)
	}
	if got["time"] == nil || got["level"] != "debug" || got["msg"] != "adapter-local threshold" || got["complete"] != true ||
		len(got) != 4 {
		t.Fatalf("global upstream settings changed adapter record %+v", got)
	}
	if upstream.GlobalLevel() != upstream.Disabled ||
		upstream.TimestampFieldName != "other-time" || upstream.LevelFieldName != "other-severity" ||
		upstream.MessageFieldName != "other-message" {
		t.Fatal("adapter modified upstream global settings")
	}
}
