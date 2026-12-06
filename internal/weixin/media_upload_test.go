package weixin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// TestAesEcbPaddedSize：PKCS7 填充后的密文长度（整块，恰好整块时再加一整块）。
func TestAesEcbPaddedSize(t *testing.T) {
	cases := []struct {
		raw, want int
	}{
		{0, 16}, {1, 16}, {15, 16}, {16, 32}, {17, 32}, {31, 32}, {32, 48},
	}
	for _, c := range cases {
		if got := aesEcbPaddedSize(c.raw); got != c.want {
			t.Errorf("aesEcbPaddedSize(%d) = %d, want %d", c.raw, got, c.want)
		}
	}
}

// TestAesEcbEncryptRoundTrip：加解密往返，中文/二进制都须还原。
func TestAesEcbEncryptRoundTrip(t *testing.T) {
	key := []byte("0123456789abcdef")
	for _, plain := range [][]byte{
		[]byte("hello"),
		[]byte("中文内容，带标点。"),
		bytes.Repeat([]byte{0x00, 0xff, 0x7f}, 33),
		{},
	} {
		cipher, err := aesEcbEncrypt(key, plain)
		if err != nil {
			t.Fatalf("加密 %q: %v", plain, err)
		}
		if len(cipher)%16 != 0 {
			t.Fatalf("密文长度 %d 不是 16 的整数倍", len(cipher))
		}
		got, err := aesEcbDecrypt(key, cipher)
		if err != nil {
			t.Fatalf("解密 %q: %v", plain, err)
		}
		if !bytes.Equal(got, plain) {
			t.Fatalf("往返不一致: got %q want %q", got, plain)
		}
	}
}

// TestBuildUploadURL：CDN 上传 URL 的固定形态（参数须 URL 转义）。
func TestBuildUploadURL(t *testing.T) {
	got := buildUploadURL("https://cdn.example/c2c", "a+b/c=", "fk 1")
	want := "https://cdn.example/c2c/upload?encrypted_query_param=a%2Bb%2Fc%3D&filekey=fk+1"
	if got != want {
		t.Fatalf("buildUploadURL = %q, want %q", got, want)
	}
}

// uploadServer 模拟 getuploadurl + CDN 上传，记录 CDN 收到的密文。
type uploadServer struct {
	t        *testing.T
	mu       sync.Mutex
	uploaded [][]byte
	// cdnStatus 按次返回；为空时恒 200。cdnHeader 按次返回 x-encrypted-param（空=不设）。
	cdnStatus []int
	cdnHeader []string
	cdnCalls  int
	lastReq   map[string]any
}

func (s *uploadServer) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/getuploadurl":
			body, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			s.mu.Lock()
			s.lastReq = m
			s.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"upload_full_url": "http://" + r.Host + "/upload?encrypted_query_param=p&filekey=f",
			})
		case "/upload":
			data, _ := io.ReadAll(r.Body)
			s.mu.Lock()
			idx := s.cdnCalls
			s.cdnCalls++
			s.uploaded = append(s.uploaded, data)
			status := 200
			if idx < len(s.cdnStatus) {
				status = s.cdnStatus[idx]
			}
			header := "download-param-ok"
			if idx < len(s.cdnHeader) {
				header = s.cdnHeader[idx]
			}
			s.mu.Unlock()
			if status != 200 {
				w.WriteHeader(status)
				return
			}
			if header != "" {
				w.Header().Set("x-encrypted-param", header)
			}
			w.WriteHeader(200)
		default:
			s.t.Errorf("unexpected path %q", r.URL.Path)
			w.WriteHeader(404)
		}
	}
}

func newUploadClient(t *testing.T, s *uploadServer) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	c := NewClient("tok", srv.URL)
	c.MediaBase = srv.URL
	c.HTTP = srv.Client()
	return c, srv
}

// TestUploadFile：getuploadurl 请求字段、CDN 收到密文、返回 base64(hex) 密钥。
func TestUploadFile(t *testing.T) {
	s := &uploadServer{t: t}
	c, _ := newUploadClient(t, s)

	plain := []byte("# 报告\n\n完整内容")
	media, err := c.UploadFile(context.Background(), "u1", plain)
	if err != nil {
		t.Fatalf("UploadFile: %v", err)
	}
	if media.EncryptQueryParam != "download-param-ok" {
		t.Fatalf("EncryptQueryParam = %q", media.EncryptQueryParam)
	}

	// aes_key 必须是 base64(32 位 hex 字符串)，不是 base64(16 字节裸密钥)。
	raw, err := base64.StdEncoding.DecodeString(media.AESKey)
	if err != nil {
		t.Fatalf("aes_key base64 解码: %v", err)
	}
	if len(raw) != 32 {
		t.Fatalf("aes_key 解码后 %d 字节, 期望 32（hex 串）: %q", len(raw), string(raw))
	}
	key, err := hex.DecodeString(string(raw))
	if err != nil || len(key) != 16 {
		t.Fatalf("aes_key 不是 hex 串: %q err=%v", string(raw), err)
	}

	// getuploadurl 请求字段。
	s.mu.Lock()
	req := s.lastReq
	s.mu.Unlock()
	if req["media_type"] != float64(uploadMediaTypeFile) {
		t.Errorf("media_type = %v, want %d", req["media_type"], uploadMediaTypeFile)
	}
	if req["to_user_id"] != "u1" {
		t.Errorf("to_user_id = %v", req["to_user_id"])
	}
	if req["rawsize"] != float64(len(plain)) {
		t.Errorf("rawsize = %v, want %d", req["rawsize"], len(plain))
	}
	if req["filesize"] != float64(aesEcbPaddedSize(len(plain))) {
		t.Errorf("filesize = %v, want %d", req["filesize"], aesEcbPaddedSize(len(plain)))
	}
	if req["no_need_thumb"] != true {
		t.Errorf("no_need_thumb = %v", req["no_need_thumb"])
	}
	if req["aeskey"] != string(raw) {
		t.Errorf("aeskey = %v, 期望与 aes_key 的 hex 串一致 %q", req["aeskey"], string(raw))
	}

	// CDN 收到的必须是密文，且能用返回的密钥解回明文。
	s.mu.Lock()
	if len(s.uploaded) != 1 {
		s.mu.Unlock()
		t.Fatalf("CDN 上传次数 = %d, want 1", len(s.uploaded))
	}
	cipher := s.uploaded[0]
	s.mu.Unlock()
	if bytes.Equal(cipher, plain) {
		t.Fatal("CDN 收到的是明文，未加密")
	}
	got, err := aesEcbDecrypt(key, cipher)
	if err != nil {
		t.Fatalf("用返回密钥解密: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("解密结果不一致: %q", got)
	}
}

// TestUploadFileRetriesMissingHeader：成功判定须 200 且带 x-encrypted-param，缺头重试。
func TestUploadFileRetriesMissingHeader(t *testing.T) {
	s := &uploadServer{t: t, cdnHeader: []string{"", "", "ok"}}
	c, _ := newUploadClient(t, s)
	media, err := c.UploadFile(context.Background(), "u1", []byte("x"))
	if err != nil {
		t.Fatalf("UploadFile: %v", err)
	}
	if media.EncryptQueryParam != "ok" {
		t.Fatalf("EncryptQueryParam = %q", media.EncryptQueryParam)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cdnCalls != 3 {
		t.Fatalf("CDN 调用次数 = %d, want 3", s.cdnCalls)
	}
}

// TestUploadFileClientErrorNoRetry：4xx 立即失败，不重试。
func TestUploadFileClientErrorNoRetry(t *testing.T) {
	s := &uploadServer{t: t, cdnStatus: []int{400}}
	c, _ := newUploadClient(t, s)
	if _, err := c.UploadFile(context.Background(), "u1", []byte("x")); err == nil {
		t.Fatal("4xx 应返回错误")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cdnCalls != 1 {
		t.Fatalf("CDN 调用次数 = %d, want 1（4xx 不重试）", s.cdnCalls)
	}
}

// TestSendFile：file_item 外形（type=4、media 三字段、len 为十进制字符串）。
func TestSendFile(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		_, _ = io.WriteString(w, `{"message_id":123}`)
	}))
	defer srv.Close()
	c := NewClient("tok", srv.URL)
	c.HTTP = srv.Client()

	id, err := c.SendFile(context.Background(), "u1", "ct-1",
		CDNMedia{EncryptQueryParam: "qp", AESKey: "a2V5"}, "报告.md", 42)
	if err != nil {
		t.Fatalf("SendFile: %v", err)
	}
	if id != "123" {
		t.Fatalf("message_id = %q", id)
	}
	msg := got["msg"].(map[string]any)
	if msg["context_token"] != "ct-1" {
		t.Errorf("context_token = %v", msg["context_token"])
	}
	items := msg["item_list"].([]any)
	item := items[0].(map[string]any)
	if item["type"] != float64(4) {
		t.Fatalf("item type = %v, want 4", item["type"])
	}
	fi := item["file_item"].(map[string]any)
	if fi["file_name"] != "报告.md" || fi["len"] != "42" {
		t.Errorf("file_item = %v", fi)
	}
	m := fi["media"].(map[string]any)
	if m["encrypt_query_param"] != "qp" || m["aes_key"] != "a2V5" || m["encrypt_type"] != float64(1) {
		t.Errorf("media = %v", m)
	}
	if strings.Contains(fi["len"].(string), ".") {
		t.Errorf("len 应为十进制整数字符串: %v", fi["len"])
	}
}
