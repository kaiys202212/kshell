package weixin

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5" //nolint:gosec // 与服务端 file_item.md5 对账用的 MD5，非安全用途
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 出站媒体（文件）上传参数与超时。
const (
	// uploadMediaTypeFile 是 getuploadurl 的文件类型（1 图 / 2 视频 / 3 文件 / 4 语音）。
	uploadMediaTypeFile = 3
	// timeoutUploadMedia 是「getuploadurl + CDN 上传」的整体超时。
	timeoutUploadMedia = 120 * time.Second
	// uploadRetry 是 CDN 上传的最大尝试次数（4xx 立即终止，不重试）。
	uploadRetry = 3
	// cdnUploadContentType 是 CDN 上传请求的内容类型。
	cdnUploadContentType = "application/octet-stream"
	// cdnEncryptedParamHeader 是 CDN 上传成功时回传的下载参数响应头。
	cdnEncryptedParamHeader = "x-encrypted-param"
	// maxOutboundMediaSize 是微信单文件上限（100 MB），超出直接拒绝。
	maxOutboundMediaSize = 100 << 20
)

// errPermanentMedia 标记不可重试的媒体错误（如 CDN 4xx）：上层重试循环应
// 立即放弃，避免对确定性失败反复上传。
var errPermanentMedia = errors.New("weixin: 媒体传输永久失败")

// UploadRequest 是 getuploadurl 的请求参数。
type UploadRequest struct {
	FileKey     string // 客户端生成的文件 key（hex）
	MediaType   int    // 1 图 / 2 视频 / 3 文件 / 4 语音
	ToUserID    string // 目标用户
	RawSize     int64  // 明文字节数
	RawFileMD5  string // 明文 MD5（hex）
	FileSize    int64  // AES-128-ECB + PKCS7 填充后的密文长度
	AESKey      string // 16 字节密钥的 hex 串
	NoNeedThumb bool   // 固定 true：只传原文件
}

// UploadTicket 是 getuploadurl 的响应：优先 upload_full_url，否则用
// upload_param + filekey 自行拼 CDN 地址。
type UploadTicket struct {
	UploadParam   string `json:"upload_param"`
	UploadFullURL string `json:"upload_full_url"`
}

// aesEcbPaddedSize 返回 PKCS7 填充后的密文长度（AES 块大小 16）。
func aesEcbPaddedSize(n int) int {
	return (n/aes.BlockSize + 1) * aes.BlockSize
}

// pkcs7Pad 按块大小补 PKCS7 填充（恰好整块时补满一整块）。
func pkcs7Pad(data []byte, blockSize int) []byte {
	pad := blockSize - len(data)%blockSize
	out := make([]byte, len(data)+pad)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(pad)
	}
	return out
}

// aesEcbEncrypt 做 AES-128-ECB 加密并补 PKCS7（Go 标准库无 ECB，逐块手写；
// 媒体密钥一次性随机生成，ECB 在此场景可接受）。
func aesEcbEncrypt(key, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	padded := pkcs7Pad(plain, block.BlockSize())
	cipher := make([]byte, len(padded))
	for i := 0; i < len(padded); i += block.BlockSize() {
		block.Encrypt(cipher[i:i+block.BlockSize()], padded[i:i+block.BlockSize()])
	}
	return cipher, nil
}

// buildUploadURL 用 upload_param + filekey 拼 CDN 上传地址（服务端未给
// upload_full_url 时的回退；参数须 URL 转义）。
func buildUploadURL(mediaBase, uploadParam, fileKey string) string {
	return strings.TrimSuffix(mediaBase, "/") + "/upload?encrypted_query_param=" +
		urlQueryEscape(uploadParam) + "&filekey=" + urlQueryEscape(fileKey)
}

// GetUploadURL 向 iLink 申请媒体上传参数。
func (c *Client) GetUploadURL(ctx context.Context, req UploadRequest) (UploadTicket, error) {
	body := map[string]any{
		"filekey":       req.FileKey,
		"media_type":    req.MediaType,
		"to_user_id":    req.ToUserID,
		"rawsize":       req.RawSize,
		"rawfilemd5":    req.RawFileMD5,
		"filesize":      req.FileSize,
		"no_need_thumb": req.NoNeedThumb,
		"aeskey":        req.AESKey,
		"base_info":     baseInfo{ChannelVersion: channelVersion},
	}
	var out UploadTicket
	if err := c.post(ctx, "/ilink/bot/getuploadurl", body, &out); err != nil {
		return UploadTicket{}, err
	}
	return out, nil
}

// UploadFile 把明文上传到微信 CDN，返回可直接用于 sendmessage 的媒体引用。
// 关键：aes_key 必须是 base64(32 位 hex 字符串)——写成 base64(16 字节裸密钥)
// 时服务端 ret=0 但微信客户端会静默丢弃文件（真机踩坑）。
func (c *Client) UploadFile(ctx context.Context, toUserID string, plain []byte) (CDNMedia, error) {
	if len(plain) == 0 {
		return CDNMedia{}, errors.New("空文件不上传")
	}
	if len(plain) > maxOutboundMediaSize {
		return CDNMedia{}, fmt.Errorf("文件 %d 字节超过微信上限 %d", len(plain), maxOutboundMediaSize)
	}
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return CDNMedia{}, fmt.Errorf("生成 AES 密钥: %w", err)
	}
	hexKey := hex.EncodeToString(key)
	cipher, err := aesEcbEncrypt(key, plain)
	if err != nil {
		return CDNMedia{}, fmt.Errorf("加密文件: %w", err)
	}
	fileKeyRaw := make([]byte, 16)
	if _, err := rand.Read(fileKeyRaw); err != nil {
		return CDNMedia{}, fmt.Errorf("生成 filekey: %w", err)
	}
	fileKey := hex.EncodeToString(fileKeyRaw)
	sum := md5.Sum(plain) //nolint:gosec // 协议要求明文 MD5，非安全用途

	uctx, cancel := context.WithTimeout(ctx, timeoutUploadMedia)
	defer cancel()
	ticket, err := c.GetUploadURL(uctx, UploadRequest{
		FileKey:     fileKey,
		MediaType:   uploadMediaTypeFile,
		ToUserID:    toUserID,
		RawSize:     int64(len(plain)),
		RawFileMD5:  hex.EncodeToString(sum[:]),
		FileSize:    int64(aesEcbPaddedSize(len(plain))),
		AESKey:      hexKey,
		NoNeedThumb: true,
	})
	if err != nil {
		return CDNMedia{}, fmt.Errorf("getuploadurl: %w", err)
	}
	uploadURL := strings.TrimSpace(ticket.UploadFullURL)
	if uploadURL == "" {
		if ticket.UploadParam == "" {
			return CDNMedia{}, errors.New("getuploadurl 未返回上传地址")
		}
		base := c.MediaBase
		if base == "" {
			base = mediaBaseDefault
		}
		uploadURL = buildUploadURL(base, ticket.UploadParam, fileKey)
	}
	param, err := c.uploadCiphertext(uctx, uploadURL, cipher)
	if err != nil {
		return CDNMedia{}, err
	}
	return CDNMedia{
		EncryptQueryParam: param,
		AESKey:            base64.StdEncoding.EncodeToString([]byte(hexKey)),
	}, nil
}

// uploadCiphertext 把密文 POST 到 CDN，返回响应头 x-encrypted-param。
// 成功判定：HTTP 200 且头非空；4xx 立即失败，其余最多 uploadRetry 次。
func (c *Client) uploadCiphertext(ctx context.Context, uploadURL string, cipher []byte) (string, error) {
	var lastErr error
	for attempt := 0; attempt < uploadRetry; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, bytes.NewReader(cipher))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", cdnUploadContentType)
		resp, err := c.HTTP.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("CDN 上传: %w", err)
			continue
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return "", fmt.Errorf("%w: CDN 上传客户端错误 %d: %s", errPermanentMedia, resp.StatusCode, strings.TrimSpace(string(msg)))
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("CDN 上传服务端错误 %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
			continue
		}
		param := strings.TrimSpace(resp.Header.Get(cdnEncryptedParamHeader))
		if param == "" {
			lastErr = errors.New("CDN 响应缺少 x-encrypted-param")
			continue
		}
		return param, nil
	}
	return "", lastErr
}

// SendFile 发送一个文件消息（item type=4）；len 为明文字节数的十进制字符串。
func (c *Client) SendFile(ctx context.Context, toUserID, contextToken string, media CDNMedia, fileName string, size int64) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeoutSendMessage)
	defer cancel()
	body := map[string]any{
		"msg": map[string]any{
			"to_user_id":    toUserID,
			"from_user_id":  "",
			"client_id":     newClientID(),
			"message_type":  2,
			"message_state": 2,
			"context_token": contextToken,
			"item_list": []map[string]any{
				{
					"type": 4,
					"file_item": map[string]any{
						"media": map[string]any{
							"encrypt_query_param": media.EncryptQueryParam,
							"aes_key":             media.AESKey,
							"encrypt_type":        1,
						},
						"file_name": fileName,
						"len":       strconv.FormatInt(size, 10),
					},
				},
			},
		},
		"base_info": baseInfo{ChannelVersion: channelVersion},
	}
	var out struct {
		MessageID flexID `json:"message_id"`
		SvrID     flexID `json:"svr_id"`
	}
	if err := c.post(ctx, "/ilink/bot/sendmessage", body, &out); err != nil {
		return "", err
	}
	if id := string(out.MessageID); id != "" {
		return id, nil
	}
	return string(out.SvrID), nil
}
