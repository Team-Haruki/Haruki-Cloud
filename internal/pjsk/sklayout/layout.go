// Package sklayout names the layouts of the ranking query and check-room
// images a user can choose between.
package sklayout

import "strings"

const (
	// Classic lists each player as lines of text.
	Classic = "classic"
	// Rich draws each player as a ranking row: leader card, honor plates and
	// player frame.
	Rich = "rich"

	// Default is the layout of a user who has not chosen one, including a
	// user with no binding. A user who chose the classic layout keeps it.
	Default = Rich
)

// aliases are the words a user may type for a layout besides its code.
var aliases = map[string]string{
	Classic: Classic,
	"old":   Classic,
	"旧":     Classic, //copylint:ignore 用户输入的样式别名
	"旧版":    Classic, //copylint:ignore 用户输入的样式别名
	"经典":    Classic, //copylint:ignore 用户输入的样式别名
	Rich:    Rich,
	"new":   Rich,
	"新":     Rich, //copylint:ignore 用户输入的样式别名
	"新版":    Rich, //copylint:ignore 用户输入的样式别名
}

// Normalize returns the layout a user input names, or "" when it names none.
func Normalize(value string) string {
	return aliases[strings.ToLower(strings.TrimSpace(value))]
}
