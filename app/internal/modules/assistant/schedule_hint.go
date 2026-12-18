package assistant

import (
	"regexp"
	"strconv"
	"strings"
)

// Suggestions only prefill the review screen. In particular, model output,
// attachments and websites cannot trigger a schedule or change an approval.
var (
	repeatHint = regexp.MustCompile(`(?i)每(?:一)?(?:周|週|星期|礼拜|禮拜)\s*([一二三四五六日天])|每(?:个|個)?工作日|每天|每日|每月\s*([0-9]{1,2})\s*[日号號]|\b(?:every\s+)?(?:weekday|weekdays|daily)\b|\bevery\s+(?:day|monday|tuesday|wednesday|thursday|friday|saturday|sunday)\b`)
	timeHint   = regexp.MustCompile(`(?i)(?:^|[^0-9])(上午|中午|下午|晚上|早上|凌晨)?\s*([0-9]{1,2}|[零一二两兩三四五六七八九十]{1,3})\s*(?:[:：]([0-9]{2})|[点點时時](?:(半)|([0-9]{1,2})分?)?|\s*([ap]m)\b)\s*([ap]m\b)?`)
)

func SuggestedSchedule(instruction string) (Schedule, bool) {
	s := strings.ToLower(instruction)
	for _, word := range []string{"取消", "不要", "停止", "暂停", "暫停", "不再", "cancel ", "do not ", "don't ", "stop "} {
		if strings.Contains(s, word) {
			return Schedule{}, false
		}
	}
	matches := repeatHint.FindAllStringSubmatch(s, 2)
	if len(matches) != 1 {
		return Schedule{}, false
	}
	m := matches[0]
	plan := Schedule{Hour: 9}
	switch {
	case m[1] != "":
		plan.Repeat = "weekly"
		for i, day := range []rune("日一二三四五六") {
			if m[1] == string(day) {
				plan.Day = i
				break
			}
		}
	case m[2] != "":
		plan.Repeat = "monthly"
		plan.Day, _ = strconv.Atoi(m[2])
	case strings.Contains(m[0], "工作日") || strings.Contains(m[0], "weekday"):
		plan.Repeat = "weekdays"
	case strings.HasPrefix(m[0], "every ") && m[0] != "every day":
		plan.Repeat = "weekly"
		for i, day := range []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"} {
			if strings.HasSuffix(m[0], day) {
				plan.Day = i
				break
			}
		}
	default:
		plan.Repeat = "daily"
	}
	if !plan.Valid() {
		return Schedule{}, false
	}
	times := timeHint.FindAllStringSubmatch(s, 2)
	if len(times) > 1 {
		return Schedule{}, false
	}
	if len(times) == 0 {
		return plan, true
	}
	x := times[0]
	hour, err := strconv.Atoi(x[2])
	if err != nil {
		hour = -1
		word := strings.NewReplacer("两", "二", "兩", "二").Replace(x[2])
		for i, v := range []string{"零", "一", "二", "三", "四", "五", "六", "七", "八", "九", "十", "十一", "十二"} {
			if word == v {
				hour = i
				break
			}
		}
		if hour < 0 {
			return Schedule{}, false
		}
	}
	ampm := x[1] + x[6] + x[7]
	if ampm != "" && (hour > 12 || hour == 0 && (ampm == "pm" || ampm == "am")) {
		return Schedule{}, false
	}
	switch ampm {
	case "下午", "晚上", "pm":
		if hour < 12 {
			hour += 12
		}
	case "中午":
		if hour < 6 {
			hour += 12
		}
	case "上午", "早上", "凌晨", "am":
		if hour == 12 {
			hour = 0
		}
	case "":
	default:
		return Schedule{}, false
	}
	plan.Hour = hour
	if x[4] != "" {
		plan.Minute = 30
	} else if v := x[3] + x[5]; v != "" {
		plan.Minute, _ = strconv.Atoi(v)
	}
	if !plan.Valid() {
		return Schedule{}, false
	}
	return plan, true
}
