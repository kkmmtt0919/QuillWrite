package intent

import (
	"regexp"
	"strconv"
)

var explicitLength = regexp.MustCompile(`([0-9]+)\s*(?:个\s*)?字`)

func CreateOptions(input string) (genre string, words int, mode string) {
	genre, words, mode = "article", 400, "outline"
	switch {
	case matchesAny(input, "小红书"):
		genre, words, mode = "xiaohongshu", 200, "direct"
	case matchesAny(input, "抖音"):
		genre, words, mode = "douyin", 200, "direct"
	case matchesAny(input, "新闻稿"):
		genre = "press_release"
	case matchesAny(input, "散文"):
		genre = "essay"
	case matchesAny(input, "文案"):
		genre, words, mode = "copy", 200, "direct"
	}
	if match := explicitLength.FindStringSubmatch(input); match != nil {
		if n, err := strconv.Atoi(match[1]); err == nil && n > 0 {
			words = n
			mode = "direct"
			if n > 400 {
				mode = "outline"
			}
		}
	}
	if matchesAny(input, "先给我提纲", "先给提纲", "先列提纲", "先出提纲", "先写提纲") {
		mode = "outline"
	}
	return
}
