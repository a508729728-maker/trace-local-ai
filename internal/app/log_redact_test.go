package app

import (
	"strings"
	"testing"
)

// goldenLogSample 是「黄金样本」：一段贴近真实业务场景的排障日志片段。
// 以后每次修改脱敏规则，都必须让本样本通过——确保敏感信息被抹掉、排障信息不被误杀。
const goldenLogSample = `2026-10-15 09:12:33 [错误] [ID:a1b2c3d4] 读取文件失败: open C:\Users\张三\AppData\Local\Temp\report.xlsx: The system cannot find the file specified
2026-10-15 09:12:33 请求头 Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c
2026-10-15 09:12:34 [警告] dial tcp 10.0.12.34:8080: i/o timeout (联系邮箱 zhangsan@example.com，电话 13812345678)`

// TestGoldenSample_SensitiveRemoved 黄金样本：敏感信息必须全部被抹除
func TestGoldenSample_SensitiveRemoved(t *testing.T) {
	out := redactLogText(goldenLogSample)

	forbidden := map[string]string{
		"真实用户名":    "张三",
		"内网IP明文":   "10.0.12.34",
		"邮箱明文":     "zhangsan@example.com",
		"手机号明文":    "13812345678",
		"JWT签名段明文": "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c",
	}
	for name, s := range forbidden {
		if strings.Contains(out, s) {
			t.Errorf("黄金样本脱敏失败：仍存在%s(%q)\n输出:\n%s", name, s, out)
		}
	}
}

// TestGoldenSample_DiagnosticPreserved 黄金样本：排障信息必须被保留（防误伤）
func TestGoldenSample_DiagnosticPreserved(t *testing.T) {
	out := redactLogText(goldenLogSample)

	mustKeep := []string{
		`C:\Users\<user>\AppData\Local\Temp\report.xlsx`, // 路径结构保留（仅掩码用户名段）
		`The system cannot find the file specified`,      // 错误原文保留
		`dial tcp 10.0.12.*:8080: i/o timeout`,           // IP 网段化 + 端口/错误保留
		`[ID:a1b2c3d4]`,                                  // trace_id 保留
	}
	for _, s := range mustKeep {
		if !strings.Contains(out, s) {
			t.Errorf("黄金样本误伤：丢失排障信息 %q\n输出:\n%s", s, out)
		}
	}
}

func TestRedactUserDirStructure(t *testing.T) {
	cases := map[string]string{
		`C:\Users\张三\Documents\a.log`:              `C:\Users\<user>\Documents\a.log`,
		`c:\users\li.si\AppData\Roaming\x`:          `c:\users\<user>\AppData\Roaming\x`,
		`/home/bob/project/main.go:12`:              `/home/<user>/project/main.go:12`,
		`/Users/alice/Library/Logs/app.log`:         `/Users/<user>/Library/Logs/app.log`,
	}
	for in, want := range cases {
		if got := redactLogText(in); got != want {
			t.Errorf("用户目录脱敏: in=%q got=%q want=%q", in, got, want)
		}
	}
}

func TestMaskIPv4(t *testing.T) {
	cases := map[string]string{
		`dial tcp 10.0.12.34:8080: i/o timeout`:        `dial tcp 10.0.12.*:8080: i/o timeout`,
		`connect to 192.168.1.1 failed`:                `connect to 192.168.1.* failed`,
		`public 8.8.8.8 unreachable`:                   `public 8.8.8.* unreachable`,
		`two ips 1.1.1.1 and 2.2.2.2 here`:             `two ips 1.1.1.* and 2.2.2.* here`,
		`version v1.2.3.4 unchanged`:                   `version v1.2.3.4 unchanged`,
		`not ip 999.1.1.1`:                             `not ip 999.1.1.1`,
		`chain 1.2.3.4.5 unchanged`:                    `chain 1.2.3.4.5 unchanged`,
	}
	for in, want := range cases {
		if got := redactLogText(in); got != want {
			t.Errorf("IPv4 网段化: in=%q got=%q want=%q", in, got, want)
		}
	}
}

func TestMaskPhoneAndEmail(t *testing.T) {
	cases := map[string]string{
		`call 13812345678 now`:            `call <phone> now`,
		`mail to zhangsan@example.com`:    `mail to <email>`,
		`ts=1792066134000 keep`:           `ts=1792066134000 keep`, // 13 位时间戳不误伤
		`port 8080 keep`:                  `port 8080 keep`,
		`date 2026-10-15 keep`:            `date 2026-10-15 keep`,
	}
	for in, want := range cases {
		if got := redactLogText(in); got != want {
			t.Errorf("手机号/邮箱脱敏: in=%q got=%q want=%q", in, got, want)
		}
	}
}

func TestRedactEmpty(t *testing.T) {
	if got := redactLogText(""); got != "" {
		t.Errorf("空串应原样返回，got=%q", got)
	}
}
