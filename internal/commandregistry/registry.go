// Package commandregistry matches bot command triggers to command handlers.
//
// A Registry is a value: the PJSK command layer builds one with every PJSK
// command (internal/pjsk/handler.NewCommandRegistry), and tests can build
// their own with only the handlers they need.
package commandregistry

import (
	"fmt"
	"strings"
	"sync"
	"unicode"

	"haruki-cloud/utils/logger"

	json "haruki-cloud/internal/jsonutil"
)

var commandRegistryLogger = logger.NewLoggerFromGlobal("CommandRegistry")

const DefaultPriority = 100

type CommandHandler interface {
	IsDisabled() bool
	GetCommands() []string
	GetPath() string
	GetPriority() int
	GetHelper() string
}

type CommandHandlerBase struct {
	Disabled bool
	Commands []string
	Path     string
	Priority int
	Helper   string
}

func (b *CommandHandlerBase) IsDisabled() bool {
	return b.Disabled
}

func (b *CommandHandlerBase) GetCommands() []string {
	return b.Commands
}

func (b *CommandHandlerBase) GetPath() string {
	return b.Path
}

func (b *CommandHandlerBase) GetPriority() int {
	return b.Priority
}

func (b *CommandHandlerBase) GetHelper() string {
	return b.Helper
}

// Registry holds registered command handlers: a trie for the fast prefix
// match, a lookup table keyed by the normalized command, and the bot routes
// the handlers serve. The zero value is not usable; call New. A nil
// *Registry matches nothing and lists no routes.
type Registry struct {
	mu       sync.RWMutex
	tree     handlerTreeNode
	lookup   map[string]*lookupEntry
	match    []*lookupEntry
	routes   map[string]*botRouteEntry
	maxDepth int
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{
		lookup: map[string]*lookupEntry{},
		routes: map[string]*botRouteEntry{},
	}
}

// Register adds handler under every command it lists and records the bot
// route it serves for module.
func (r *Registry) Register(module string, handler CommandHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, command := range handler.GetCommands() {
		if depth := r.tree.add(0, 0, []rune(command), handler); depth > r.maxDepth {
			r.maxDepth = depth
		}
		r.registerLookupLocked(command, handler)
	}
	r.registerBotRouteLocked(module, handler)
}

// Match returns the handler whose command is the best prefix of message.
func (r *Registry) Match(message string) MatchedHandler {
	if r == nil {
		return MatchedHandler{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	messageRune := []rune(message)
	matched := r.tree.get(messageRune, 0, MatchedHandler{})
	if matched.Handler != nil && !matched.Handler.IsDisabled() {
		if prefixLength, ok := MatchCommandPrefix(message, matched.Command); ok {
			matched.PrefixLength = prefixLength
			matched.ArgText = messageRune[prefixLength:]
			return matched
		}
	}
	matched = r.matchStrictLocked(message)
	if matched.Handler == nil || matched.Handler.IsDisabled() {
		return MatchedHandler{}
	}
	matched.ArgText = messageRune[matched.PrefixLength:]
	return matched
}

// Lookup returns the handler registered for exactly command, ignoring case
// and command separators.
func (r *Registry) Lookup(command string) (MatchedHandler, bool) {
	if r == nil {
		return MatchedHandler{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	entry := r.lookup[normalizeCommandKey(command)]
	if entry == nil || entry.handler == nil || entry.handler.IsDisabled() {
		return MatchedHandler{}, false
	}
	return MatchedHandler{
		Command: entry.command,
		Handler: entry.handler,
	}, true
}

func IsCommandSeg(r rune) bool {
	switch r {
	case ' ':
		return true
	case '_':
		return true
	case '-':
		return true
	case '.':
		return true
	default:
		return false
	}
}

func ExtractCommandArgs(message, command string) (string, bool) {
	prefixLength, ok := MatchCommandPrefix(message, command)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(string([]rune(message)[prefixLength:])), true
}

func MatchCommandPrefix(message, command string) (int, bool) {
	messageRunes := []rune(message)
	commandRunes := []rune(command)
	messageIndex := 0
	for commandIndex := 0; commandIndex < len(commandRunes); {
		nextCommandIndex, skippedCommandSeg := skipCommandSegments(commandRunes, commandIndex)
		if nextCommandIndex >= len(commandRunes) {
			break
		}
		commandIndex = nextCommandIndex
		if skippedCommandSeg {
			messageIndex = skipMessageSegments(messageRunes, messageIndex)
		} else if messageIndex < len(messageRunes) && IsCommandSeg(messageRunes[messageIndex]) {
			return 0, false
		}
		if messageIndex >= len(messageRunes) {
			return 0, false
		}

		if unicode.ToLower(messageRunes[messageIndex]) != unicode.ToLower(commandRunes[commandIndex]) {
			return 0, false
		}

		messageIndex++
		commandIndex++
	}
	return messageIndex, true
}

func skipCommandSegments(command []rune, index int) (int, bool) {
	start := index
	for index < len(command) && IsCommandSeg(command[index]) {
		index++
	}
	return index, index > start
}

func skipMessageSegments(message []rune, index int) int {
	for index < len(message) && IsCommandSeg(message[index]) {
		index++
	}
	return index
}

type handlerTreeNode struct {
	priority int
	depth    int
	command  string
	handler  CommandHandler
	children map[rune]*handlerTreeNode
}

// add inserts handler at command and returns the depth of its node.
func (t *handlerTreeNode) add(depth, index int, command []rune, handler CommandHandler) int {
	var nextR rune
	for _, r := range command[index:] {
		index++
		if IsCommandSeg(r) {
			continue
		}
		nextR = unicode.ToLower(r)
		break
	}
	if nextR == 0 {
		handlerPriority := handler.GetPriority()
		if t.handler != nil && !t.handler.IsDisabled() {
			commandRegistryLogger.Warn("command handler already registered",
				"command", string(command),
				"existing_command", t.command,
				"existing_priority", t.priority,
				"new_priority", handlerPriority,
			)
			if !shouldReplaceRegisteredHandler(t.handler, handler) {
				return depth
			}
			commandRegistryLogger.Info("command handler replaced", "command", string(command))
		}
		t.priority = handlerPriority
		t.command = string(command)
		t.depth = depth
		t.handler = handler
		return depth
	}
	if t.children == nil {
		t.children = make(map[rune]*handlerTreeNode)
	}
	child := t.children[nextR]
	if child == nil {
		child = &handlerTreeNode{}
	}
	t.children[nextR] = child
	return child.add(depth+1, index, command, handler)
}

type lookupEntry struct {
	command string
	handler CommandHandler
}

type MatchedHandler struct {
	Command      string
	PrefixLength int
	ArgText      []rune
	Handler      CommandHandler
}

func (r *Registry) registerLookupLocked(command string, handler CommandHandler) {
	key := normalizeCommandKey(command)
	if key == "" {
		return
	}
	r.match = append(r.match, &lookupEntry{
		command: command,
		handler: handler,
	})

	existing := r.lookup[key]
	if existing != nil && existing.handler != nil && !existing.handler.IsDisabled() {
		if !shouldReplaceRegisteredHandler(existing.handler, handler) {
			return
		}
	}
	r.lookup[key] = &lookupEntry{
		command: command,
		handler: handler,
	}
}

func shouldReplaceRegisteredHandler(existing, incoming CommandHandler) bool {
	if existing == nil || existing.IsDisabled() {
		return true
	}

	existingPriority := existing.GetPriority()
	incomingPriority := incoming.GetPriority()
	return incomingPriority > 0 && (incomingPriority < existingPriority || existingPriority == 0)
}

func normalizeCommandKey(command string) string {
	var normalized []rune
	for _, r := range command {
		if IsCommandSeg(r) {
			continue
		}
		normalized = append(normalized, unicode.ToLower(r))
	}
	return string(normalized)
}

func (r *Registry) matchStrictLocked(message string) MatchedHandler {
	var best MatchedHandler
	for _, entry := range r.match {
		if entry == nil || entry.handler == nil || entry.handler.IsDisabled() {
			continue
		}
		prefixLength, ok := MatchCommandPrefix(message, entry.command)
		if !ok {
			continue
		}
		if !shouldPreferCommandMatch(entry, prefixLength, best) {
			continue
		}
		best.Command = entry.command
		best.PrefixLength = prefixLength
		best.Handler = entry.handler
	}
	return best
}

func shouldPreferCommandMatch(entry *lookupEntry, prefixLength int, current MatchedHandler) bool {
	if current.Handler == nil || current.Handler.IsDisabled() {
		return true
	}
	if prefixLength != current.PrefixLength {
		return prefixLength > current.PrefixLength
	}
	entryPriority := entry.handler.GetPriority()
	currentPriority := current.Handler.GetPriority()
	if entryPriority != currentPriority {
		if entryPriority == 0 {
			return false
		}
		if currentPriority == 0 {
			return true
		}
		return entryPriority < currentPriority
	}
	return len([]rune(entry.command)) > len([]rune(current.Command))
}

func (t *handlerTreeNode) get(command []rune, prefixLength int, matched MatchedHandler) MatchedHandler {
	matchedPriority := 0
	if matched.Handler != nil && !matched.Handler.IsDisabled() {
		matchedPriority = matched.Handler.GetPriority()
	}
	if t.handler != nil &&
		(matchedPriority == 0 ||
			(t.priority > 0 && t.priority <= matchedPriority)) {
		matched.Command = t.command
		matched.PrefixLength = prefixLength
		matched.Handler = t.handler
	}
	var nextR rune
	for i, r := range command {
		prefixLength++
		if IsCommandSeg(r) {
			continue
		}
		nextR = unicode.ToLower(r)
		command = command[i+1:]
		break
	}
	if nextR == 0 {
		return matched
	}
	if t.children == nil {
		return matched
	}
	child := t.children[nextR]
	if child == nil {
		return matched
	}
	return child.get(command, prefixLength, matched)
}

func (t *handlerTreeNode) Json() []byte {
	if t == nil {
		return nil
	}
	jsonMap := make(map[string]any)
	jsonMap["command"] = t.command
	jsonMap["priority"] = t.priority
	jsonMap["depth"] = t.depth
	if len(t.children) == 0 {
		jsonMap["children"] = nil
	} else {
		childrenMap := make(map[string]json.RawMessage)
		for k, c := range t.children {
			childrenMap[string(k)] = c.Json()
		}
		jsonMap["children"] = childrenMap
	}
	result, err := json.Marshal(jsonMap)
	if err != nil {
		commandRegistryLogger.Error("command handler tree marshal failed", "error_type", fmt.Sprintf("%T", err))
	}
	return result
}

// LogTree logs the size and depth of the command trie at debug level.
func (r *Registry) LogTree() {
	if r == nil {
		return
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	message := r.tree.Json()
	commandRegistryLogger.Debug("command handler tree built",
		"tree_bytes", len(message),
		"max_depth", r.maxDepth,
	)
}
