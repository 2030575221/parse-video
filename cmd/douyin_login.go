package cmd

import (
	"github.com/spf13/cobra"
	"github.com/wujunwei928/parse-video/parser"
)

var douyinLoginCmd = &cobra.Command{
	Use:   "login-douyin",
	Short: "打开抖音商城专用浏览器登录窗口",
	Long:  "使用 parse-video 专用的 Chrome 配置目录登录抖音商城。登录完成后关闭窗口，解析器会复用该会话。",
	RunE: func(cmd *cobra.Command, args []string) error {
		profileDir, err := parser.OpenDouyinProductLoginWindow()
		if err != nil {
			return err
		}
		cmd.Printf("已打开抖音商城专用浏览器。登录完成后关闭窗口，再重新解析。\n会话保存在：%s\n", profileDir)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(douyinLoginCmd)
}
