package cmd

import "testing"

func TestDouyinProductVideoDownloadHosts(t *testing.T) {
	shareHosts := []struct {
		host string
		want bool
	}{
		{host: "haohuo.jinritemai.com", want: true},
		{host: "v.douyin.com", want: true},
		{host: "jinritemai.com.example.org", want: false},
	}
	for _, test := range shareHosts {
		if got := isDouyinShareHost(test.host); got != test.want {
			t.Errorf("isDouyinShareHost(%q) = %t, want %t", test.host, got, test.want)
		}
	}

	mediaHosts := []struct {
		host string
		want bool
	}{
		{host: "v3-dy-o.zjcdn.com", want: true},
		{host: "zjcdn.com", want: true},
		{host: "v1.douyinvod.com", want: true},
		{host: "zjcdn.com.example.org", want: false},
	}
	for _, test := range mediaHosts {
		if got := isDouyinMediaHost(test.host); got != test.want {
			t.Errorf("isDouyinMediaHost(%q) = %t, want %t", test.host, got, test.want)
		}
	}
}
