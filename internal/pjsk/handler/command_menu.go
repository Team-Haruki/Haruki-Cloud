package handler

import (
	"strings"
	"sync"

	"haruki-cloud/internal/i18n"
)

// CommandMenu is how a command appears in the command menus of Discord and
// Telegram.
type CommandMenu struct {
	// Name is the Latin name for Telegram, which allows no other letters. It is
	// not a command: the client replaces it with Command before matching, so
	// words like "bind" do not trigger the bot in ordinary groups.
	Name string
	// Command is the registered command the entry stands for. Without the slash
	// it is also a valid name of a Discord slash command.
	Command string
	// Description is one line, at most menuDescriptionLimit characters.
	Description string
}

const (
	// menuDescriptionLimit is Discord's limit; Telegram allows more.
	menuDescriptionLimit = 100
	// menuCommandLimit leaves room for the client's own entries: both platforms
	// allow 100, and it adds /haruki on Discord and /start on Telegram.
	menuCommandLimit = 98
)

// menuCommands lists the commands shown in the menus by route path, the most
// used first. Every other command still works as text.
var menuCommands = []struct{ path, name, command string }{
	{"deck/event", "deck", "/活动组卡"},         //copylint:ignore 指令触发词
	{"sk/check-room", "cf", "/查房"},          //copylint:ignore 指令触发词
	{"card/detail", "card_info", "/查卡"},     //copylint:ignore 指令触发词
	{"mysekai/overview", "msam", "/烤森总览"},   //copylint:ignore 指令触发词
	{"profile", "profile", "/个人信息"},         //copylint:ignore 指令触发词
	{"card/image", "card", "/查卡面"},          //copylint:ignore 指令触发词
	{"card/box", "box", "/查箱"},              //copylint:ignore 指令触发词
	{"sk/predict", "skp", "/榜线预测"},          //copylint:ignore 指令触发词
	{"music", "song", "/查曲"},                //copylint:ignore 指令触发词
	{"event", "event", "/查活动"},              //copylint:ignore 指令触发词
	{"music/chart", "chart", "/谱面预览"},       //copylint:ignore 指令触发词
	{"sk/speed", "sks", "/时速"},              //copylint:ignore 指令触发词
	{"inventory/list", "inventory", "/查背包"}, //copylint:ignore 指令触发词
	{"deck/score-up", "scoreup", "/实效"},     //copylint:ignore 指令触发词
	{"sk/query", "sk", "/sk"},
	{"sk/csb", "csb", "/查水表"},                                //copylint:ignore 指令触发词
	{"deck/challenge", "challenge", "/挑战组卡"},                 //copylint:ignore 指令触发词
	{"profile/bind", "bind", "/绑定"},                          //copylint:ignore 指令触发词
	{"education/character-mission", "cr_mission", "/角色等级任务"}, //copylint:ignore 指令触发词
	{"music/list", "music_list", "/歌曲列表"},                    //copylint:ignore 指令触发词
	{"event/list", "events", "/活动列表"},                        //copylint:ignore 指令触发词
	{"deck/no-event", "best_deck", "/长草组卡"},                  //copylint:ignore 指令触发词
	{"sk/daily-speed", "skds", "/日速"},                        //copylint:ignore 指令触发词
	{"education/leader", "leader", "/队长次数"},                  //copylint:ignore 指令触发词
	{"profile/bind/list", "accounts", "/绑定列表"},               //copylint:ignore 指令触发词
	{"profile/uid", "uid", "/查uid"},                          //copylint:ignore 指令触发词
	{"sk/line", "skl", "/榜线"},                                //copylint:ignore 指令触发词
	{"music/rewards", "rewards", "/歌曲奖励"},                    //copylint:ignore 指令触发词
	{"education/power", "power", "/角色加成"},                    //copylint:ignore 指令触发词
	{"deck/mysekai", "mysekai_deck", "/烤森组卡"},                //copylint:ignore 指令触发词
	{"mysekai/map", "msm", "/烤森地图"},                          //copylint:ignore 指令触发词
	{"mysekai/resource", "msa", "/烤森资源"},                     //copylint:ignore 指令触发词
	{"mysekai/door-upgrade", "msg", "/烤森大门升级"},               //copylint:ignore 指令触发词
	{"event/planner", "planner", "/活动规划"},                    //copylint:ignore 指令触发词
	{"profile/check-data", "sud", "/抓包状态"},                   //copylint:ignore 指令触发词
	{"profile/custom-profile-card", "cp", "/自定义个人信息"},        //copylint:ignore 指令触发词
	{"music/progress", "progress", "/打歌进度"},                  //copylint:ignore 指令触发词
	{"education/bonds", "bonds", "/羁绊等级"},                    //copylint:ignore 指令触发词
	{"profile/bg/upload", "upload_bg", "/上传个人信息背景"},          //copylint:ignore 指令触发词
	{"education/area", "area", "/区域道具"},                      //copylint:ignore 指令触发词
	{"misc/birthday", "birthday", "/角色生日"},                   //copylint:ignore 指令触发词
	{"profile/link", "link", "/关联"},                          //copylint:ignore 指令触发词
	{"profile/unlink", "unlink", "/取消关联"},                    //copylint:ignore 指令触发词
}

// CommandMenus returns the menu entries by route path.
var CommandMenus = sync.OnceValue(func() map[string]CommandMenu {
	menus := make(map[string]CommandMenu, len(menuCommands))
	for _, entry := range menuCommands {
		description := menuDescription(entry.path)
		if description == "" {
			// Both platforms refuse an entry without a description.
			continue
		}
		menus[entry.path] = CommandMenu{Name: entry.name, Command: entry.command, Description: description}
	}
	return menus
})

// menuDescription is the title and the first sentence of the route's help
// document: the title explains the short Latin names.
func menuDescription(path string) string {
	markdown, ok, err := readCommandHelpMarkdown(path)
	if err != nil || !ok {
		return ""
	}
	heading, rest, _ := strings.Cut(markdown, "\n")
	title, isTitle := strings.CutPrefix(heading, "# ")
	paragraph, _, _ := strings.Cut(strings.TrimSpace(rest), "\n")
	summary, _, _ := strings.Cut(paragraph, "。")
	if !isTitle || summary == "" {
		return ""
	}
	return i18n.T("usage.menu.line", i18n.Data{"Title": strings.TrimSpace(title), "Summary": summary})
}

// PrivateReplyPath reports whether the reply of a route is only for the
// requester. A confirmation number shown to a whole group cannot be told from
// another user's.
func PrivateReplyPath(path string) bool {
	return path == "profile/link" || path == "profile/unlink"
}
