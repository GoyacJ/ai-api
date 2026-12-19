package service

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

// ErrOwnedGroupRequired 表示自用令牌没有选择任何本人配置组。
var ErrOwnedGroupRequired = errors.New("自用令牌必须选择一个本人配置的分组")

// ResolveOwnedTokenGroup 把一个 route_scope=owned 的令牌解析为它唯一可以使用的
// 私有路由组 owner_<uid>:<digest>。
//
// 授权完全由服务端推导：用户 ID 取令牌所有者，组名取令牌持久化的 OwnedGroup。
// 因此客户端即使伪造请求体、分组参数或渠道 pin，也无法命中别人的私有组——
// 私有组名不可枚举，且这里始终用认证身份重新计算。
//
// 令牌保存的组名必须真实存在于该用户本人的渠道配置中。渠道被删除、改组或改归属后，
// 旧自用令牌会在下一次请求时按当前渠道配置重新判定而失效，不需要额外的失效任务。
func ResolveOwnedTokenGroup(token *model.Token) (string, error) {
	if token == nil {
		return "", ErrOwnedGroupRequired
	}
	group := strings.TrimSpace(token.OwnedGroup)
	if group == "" {
		return "", ErrOwnedGroupRequired
	}
	// 私有组名与市场组名都不是用户可选择的「配置组」，禁止它们出现在这里，
	// 否则一个自用令牌就能指向别的用户或某个市场挂单的路由池。
	if constant.IsOwnedGroup(group) || constant.IsMarketplaceGroup(group) {
		return "", errors.New("分组无效")
	}
	if err := ValidateOwnedGroupForUser(token.UserId, group); err != nil {
		return "", err
	}
	return constant.OwnedGroup(token.UserId, group), nil
}

// ValidateOwnedGroupForUser 确认该组名确实由这个用户的渠道配置启用。
func ValidateOwnedGroupForUser(userId int, group string) error {
	if userId <= 0 {
		return errors.New("用户无效")
	}
	group = strings.TrimSpace(group)
	if group == "" {
		return ErrOwnedGroupRequired
	}
	if constant.IsOwnedGroup(group) || constant.IsMarketplaceGroup(group) {
		return errors.New("分组无效")
	}
	exists, err := model.UserOwnsChannelGroup(userId, group)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("分组 %s 不存在或不属于本人渠道", group)
	}
	return nil
}

// ResolveOwnedTokenChannel validates the persisted channel binding against the
// current row, never a client pin or a possibly stale channel-cache snapshot.
func ResolveOwnedTokenChannel(token *model.Token) (*model.Channel, error) {
	if token == nil || token.UserId <= 0 || token.OwnedChannelId <= 0 {
		return nil, errors.New("Invalid parameters")
	}
	channel, err := model.GetChannelById(token.OwnedChannelId, false)
	if err != nil {
		return nil, errors.New("Channel does not exist")
	}
	if channel.OwnerUserId != token.UserId || !channel.IsPersonal() {
		return nil, errors.New("Channel does not exist")
	}
	return channel, nil
}

func ValidateOwnedChannelForUser(userId, channelId int) error {
	_, err := ResolveOwnedTokenChannel(&model.Token{UserId: userId, OwnedChannelId: channelId})
	return err
}
