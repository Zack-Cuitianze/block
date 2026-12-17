package collab

import (
	"fmt"
	"strings"

	"block/internal/theme"
)

// Relays and hosts always put Chinese text on the wire, whatever language they
// run in, so old clients and the browser page keep working. The receiving app
// translates it here, in its own interface language.
var wireTextEN = map[string]string{
	"房主已停止共享连接":           "The host stopped sharing",
	"握手请求格式无效":            "The connection request was invalid",
	"缺少设备节点标识":            "The device ID is missing",
	"访问密码或授权凭证无效":         "The passcode or access key is invalid",
	"无法验证发起人":             "Couldn’t verify the host",
	"房间不存在或尚未由房主初始化":      "The room doesn’t exist or hasn’t been set up by the host",
	"保存房间元数据失败":           "The server couldn’t save the room",
	"邀请已失效，请向发起人索取新链接":    "The invite has expired. Ask the host for a new link",
	"访客身份校验失败":            "Couldn’t verify this guest",
	"发起人已禁止此设备访问":         "The host blocked this device",
	"访问密码错误或已被房主重置":       "The passcode is wrong or was reset by the host",
	"发起人的 Block 暂时离线":     "The host’s Block is offline",
	"只读成员无权修改协同文档内容":      "You have read-only access to this note",
	"协同密钥版本已变更，请重新输入最新密码": "The key changed. Enter the latest passcode",
	"发起人已暂停你的访问权限":        "The host paused your access",
	"发起人已允许编辑":            "The host allowed you to edit",
	"发起人已切换为只读查看":         "The host switched you to read-only",
	"房主已重置访问密码，旧邀请链接已失效":  "The host reset the passcode, so old invite links no longer work",
	"发起人已结束协同":            "The host ended the session",
	"Block 桌面端":           "Block desktop",
	"浏览器":                 "Browser",
}

func localizeWireText(text string) string {
	if theme.IsEn() {
		if en, ok := wireTextEN[text]; ok {
			return en
		}
	}
	return text
}

// localizedMessage is the payload's text in the interface language. The version
// mismatch carries numbers, so it is rebuilt from the structured fields.
func (e *ErrorPayload) localizedMessage() string {
	if e.Code == ErrCodeProtocolIncompatible && e.ServerMinProtocol != "" && theme.IsEn() {
		return fmt.Sprintf("Incompatible versions: this Block supports %s–%s, the server supports %s–%s",
			ProtocolMinVersion, ProtocolMaxVersion, e.ServerMinProtocol, e.ServerMaxProtocol)
	}
	return localizeWireText(e.Message)
}

// DeviceTags splits a guest's device hint ("Chrome · macOS") into one label per
// tag, in the interface language.
func DeviceTags(hint string) []string {
	var tags []string
	for _, part := range strings.Split(hint, "·") {
		if part = strings.TrimSpace(part); part != "" {
			tags = append(tags, localizeWireText(part))
		}
	}
	return tags
}
