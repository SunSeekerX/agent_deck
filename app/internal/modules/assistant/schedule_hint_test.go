package assistant

import "testing"

func TestScheduleHintOnlyUnambiguousRecurrences(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		input string
		want  Schedule
	}{
		{"每周五下午五点帮我写周报", Schedule{"weekly", 17, 0, 5}},
		{"请每个工作日早上 9:05 汇总", Schedule{"weekdays", 9, 5, 0}},
		{"每週日 17：30 生成摘要", Schedule{"weekly", 17, 30, 0}},
		{"每天晚上八点半", Schedule{"daily", 20, 30, 0}},
		{"每月31号上午10点15分提醒我", Schedule{"monthly", 10, 15, 31}},
		{"Every Monday at 5:30 pm", Schedule{"weekly", 17, 30, 1}},
		{"every day at 12am", Schedule{"daily", 0, 0, 0}},
		{"every Friday at 4pm", Schedule{"weekly", 16, 0, 5}},
	} {
		got, ok := SuggestedSchedule(tc.input)
		if !ok || got != tc.want {
			t.Errorf("%s got %#v %v want %#v", tc.input, got, ok, tc.want)
		}
	}
	for _, s := range []string{"这个周五", "不要每天发", "every day 25:10", "every day at 5pm or 6pm", "每周五和每周三", "每月32号", "cancel every Friday", "每天 23:77"} {
		if v, ok := SuggestedSchedule(s); ok {
			t.Errorf("unexpected suggestion for %q: %+v", s, v)
		}
	}
}
