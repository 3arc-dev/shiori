package macos

import (
	_ "embed"
	"encoding/json"
	"sync"
)

//go:embed Sources/ShioriApp/Base16/catalog.json
var catalog []byte

var themeIDs = sync.OnceValue(func() map[string]bool {
	var themes []struct{ ID string }
	if err := json.Unmarshal(catalog, &themes); err != nil {
		panic(err)
	}
	ids := make(map[string]bool, len(themes))
	for _, theme := range themes {
		ids[theme.ID] = true
	}
	return ids
})

func BuiltInTheme(id string) bool { return themeIDs()[id] }
