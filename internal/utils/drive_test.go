package utils

import "testing"

// TestRemapPath 盘符重映射：GetDriveLetter 返回的盘符自带冒号，重映射必须仍得到合法路径
func TestRemapPath(t *testing.T) {
	cases := []struct {
		name         string
		oldPath      string
		currentDrive string
		want         string
	}{
		{"基本重映射", `D:\Docs\a.txt`, "E:", `E:\Docs\a.txt`},
		{"驱动无冒号", `D:\Docs\a.txt`, "E", `E:\Docs\a.txt`},
		{"旧盘符小写", `d:\Docs\a.txt`, "E:", `E:\Docs\a.txt`},
		{"当前盘符小写", `D:\Docs\a.txt`, "e:", `E:\Docs\a.txt`},
		{"同盘不变", `D:\Docs\a.txt`, "D:", `D:\Docs\a.txt`},
		{"卷根", `D:\`, "E:", `E:\`},
		{"非盘符路径原样返回", `\\server\share\a.txt`, "E:", `\\server\share\a.txt`},
		{"空当前盘符原样返回", `D:\a.txt`, "", `D:\a.txt`},
	}
	for _, c := range cases {
		if got := RemapPath(c.oldPath, "SERIAL", c.currentDrive); got != c.want {
			t.Errorf("%s: RemapPath(%q, %q) = %q, want %q", c.name, c.oldPath, c.currentDrive, got, c.want)
		}
	}
}
