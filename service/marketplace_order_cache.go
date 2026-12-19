package service

import (
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/cachex"

	"github.com/samber/hot"
	"gorm.io/gorm"
)

// Order state is cached for non-authoritative consumers only. Authorization
// always reads the primary row so another gateway's L1 cannot delay revocation.
// Mutations still invalidate the shared entry for compatible consumers.
const (
	marketplaceOrderCacheNamespace = "marketplace_order:v1"
	// marketplaceOrderCacheTTL 与方案要求的 60s 一致。
	marketplaceOrderCacheTTL = 60 * time.Second
)

var (
	marketplaceOrderCacheOnce sync.Once
	marketplaceOrderCache     *cachex.HybridCache[MarketplaceOrderState]
)

// MarketplaceOrderState 是鉴权分支需要的订单最小状态。
type MarketplaceOrderState struct {
	Id                 int
	Status             string
	ExpiredTime        int64
	ListingId          int
	SellerId           int
	TokenId            int
	BuyerId            int
	SubscriptionPlanId int
	ChannelId          int
	SnapshotVersion    int
	// Mode 是订单的套餐模式。鉴权阶段就要拿到它，因为端点资格校验必须在进入
	// 上游之前完成：task 与 WebSocket 路径不会执行文本定价，靠定价阶段填值会
	// 让这些入口绕过 token 套餐的端点限制。
	Mode string
}

func marketplaceOrderCacheKey(orderId int) string {
	if orderId <= 0 {
		return ""
	}
	return strconv.Itoa(orderId)
}

func getMarketplaceOrderCache() *cachex.HybridCache[MarketplaceOrderState] {
	marketplaceOrderCacheOnce.Do(func() {
		marketplaceOrderCache = cachex.NewHybridCache[MarketplaceOrderState](cachex.HybridCacheConfig[MarketplaceOrderState]{
			Namespace: cachex.Namespace(marketplaceOrderCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.JSONCodec[MarketplaceOrderState]{},
			Memory: func() *hot.HotCache[string, MarketplaceOrderState] {
				return hot.NewHotCache[string, MarketplaceOrderState](hot.LRU, 10000).
					WithTTL(marketplaceOrderCacheTTL).
					WithJanitor().
					Build()
			},
		})
	})
	return marketplaceOrderCache
}

// GetMarketplaceOrderState reads authoritative order state and updates the cache.
// A missing order returns (nil, nil); callers must deny it.
func GetMarketplaceOrderState(orderId int) (*MarketplaceOrderState, error) {
	if orderId <= 0 {
		return nil, nil
	}
	cache := getMarketplaceOrderCache()
	// Authorization reads the authoritative row on every request. Redis deletion
	// cannot invalidate another process's L1 cache, so a cached active state is
	// not sufficient evidence after a cross-instance refund or suspension.
	order, err := model.GetMarketplaceOrderById(orderId)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	state := MarketplaceOrderState{
		Id:                 order.Id,
		Status:             order.Status,
		ExpiredTime:        order.ExpiredTime,
		ListingId:          order.ListingId,
		SellerId:           order.SellerId,
		BuyerId:            order.BuyerId,
		TokenId:            order.TokenId,
		SubscriptionPlanId: order.SubscriptionPlanId,
		ChannelId:          order.ChannelId,
		SnapshotVersion:    order.SnapshotVersion,
		Mode:               model.MarketplaceOrderMode(order),
	}
	if err := cache.SetWithTTL(marketplaceOrderCacheKey(orderId), state, marketplaceOrderCacheTTL); err != nil {
		common.SysLog("failed to cache marketplace order state: " + err.Error())
	}
	return &state, nil
}

// InvalidateMarketplaceOrder 在订单状态变更后立即失效缓存。
func InvalidateMarketplaceOrder(orderId int) {
	if orderId <= 0 {
		return
	}
	if _, err := getMarketplaceOrderCache().DeleteMany([]string{marketplaceOrderCacheKey(orderId)}); err != nil {
		common.SysLog("failed to invalidate marketplace order cache: " + err.Error())
	}
}

// MarketplaceOrderUsable 判断订单当前是否可用于鉴权放行。
//
// ExpiredTime == 0 表示这张订单没有时间到期（tokens 模式），而不是「已经过期」：
// 到期任务同样把 0 当作永不到期（见 ExpireDueMarketplaceOrders）。tokens 订单的
// 停止条件是 token 耗尽，由订单的 token 计数与 P3 的结算路径判定。
func MarketplaceOrderUsable(state *MarketplaceOrderState, now int64) bool {
	if state == nil {
		return false
	}
	if state.Status != constant.MarketplaceOrderStatusActive {
		return false
	}
	return state.ExpiredTime == 0 || state.ExpiredTime > now
}
