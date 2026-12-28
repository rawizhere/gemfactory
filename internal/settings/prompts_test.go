package settings

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"gemfactory/migrations"
)

// The web panel edits the DB copy; the code default must match the latest seeded prompt so clearing the field changes nothing.
func TestDefaultPromptMatchesLatestMigration(t *testing.T) {
	sql, err := migrations.FS.ReadFile("000021_translation_prompt_latin_names.up.sql")
	require.NoError(t, err)
	require.Contains(t, string(sql), strings.ReplaceAll(defaultTranslationPrompt, "'", "''"))
}
