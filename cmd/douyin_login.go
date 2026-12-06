package cmd

import (
	"github.com/spf13/cobra"
	"github.com/wujunwei928/parse-video/parser"
)

var douyinLoginCmd = &cobra.Command{
	Use:   "login-douyin [抖音商品分享链接]",
	Short: "打开抖音商城专用浏览器登录窗口",
	Long:  "使用 parse-video 专用的 Chrome 配置目录打开抖音商城或指定商品页。登录完成后关闭窗口，解析器会复用该会话。",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		shareURL := ""
		if len(args) > 0 {
			shareURL = args[0]
		}
		profileDir, err := parser.OpenDouyinProductLoginWindow(shareURL)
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
