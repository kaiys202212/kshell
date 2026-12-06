package config

import (
	"path/filepath"
	"testing"
)

// TestWeixinDefault：缺失配置走默认值，Weixin 保持零值。
func TestWeixinDefault(t *testing.T) {
	dir := t.TempDir()
	p := Layout{
		Root:   dir,
		Config: filepath.Join(dir, "config.yaml"),
		Cache:  filepath.Join(dir, "cache"),
	}
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Weixin != (WeixinConfig{}) {
		t.Fatalf("Weixin = %+v, want 零值", cfg.Weixin)
	}
}

// TestWeixinSummaryOn：汇总开关缺省开启，显式 false 才关闭。
func TestWeixinSummaryOn(t *testing.T) {
	var c WeixinConfig
	if !c.SummaryOn() {
		t.Fatal("Summary 未配置时应视为开启")
	}
	off := false
	c.Summary = &off
	if c.SummaryOn() {
		t.Fatal("显式 false 应关闭汇总")
	}
	on := true
	c.Summary = &on
	if !c.SummaryOn() {
		t.Fatal("显式 true 应开启汇总")
	}
}

// TestWeixinSummaryRoundTrip：显式 false 经 Save/Load 后仍为 false（指针不丢）。
func TestWeixinSummaryRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := Layout{
		Root:   dir,
		Config: filepath.Join(dir, "config.yaml"),
		Cache:  filepath.Join(dir, "cache"),
	}
	off := false
	cfg := Default()
	cfg.Weixin = WeixinConfig{Enabled: true, Token: "tok", Wxid: "wxid_abc", Summary: &off}
	if err := Save(p, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Weixin.SummaryOn() {
		t.Fatalf("显式 false 未持久化: %+v", loaded.Weixin)
	}
}

// TestWeixinRoundTrip：Save 后 Load，Weixin 三字段须一致。
func TestWeixinRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := Layout{
		Root:   dir,
		Config: filepath.Join(dir, "config.yaml"),
		Cache:  filepath.Join(dir, "cache"),
	}
	cfg := Default()
	cfg.Weixin = WeixinConfig{Enabled: true, Token: "tok", Wxid: "wxid_abc"}
	if err := Save(p, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Weixin != cfg.Weixin {
		t.Fatalf("round trip Weixin = %+v, want %+v", loaded.Weixin, cfg.Weixin)
	}
}
