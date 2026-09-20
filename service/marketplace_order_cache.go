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

// 订单状态缓存：鉴权分支每个请求都要判断订单是否可用，因此用短 TTL 缓存降低
// 数据库压力。任何订单状态变更都必须调用 InvalidateMarketplaceOrder 立即失效。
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
	Id          int
	Status      string
	ExpiredTime int64
	ListingId   int
	SellerId    int
	BuyerId     int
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

// GetMarketplaceOrderState 读取订单状态，未命中时回源数据库并回填缓存。
// 订单不存在时返回 (nil, nil)。
func GetMarketplaceOrderState(orderId int) (*MarketplaceOrderState, error) {
	if orderId <= 0 {
		return nil, nil
	}
	cache := getMarketplaceOrderCache()
	if state, found, err := cache.Get(marketplaceOrderCacheKey(orderId)); err == nil && found {
		return &state, nil
	}
	order, err := model.GetMarketplaceOrderById(orderId)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	state := MarketplaceOrderState{
		Id:          order.Id,
		Status:      order.Status,
		ExpiredTime: order.ExpiredTime,
		ListingId:   order.ListingId,
		SellerId:    order.SellerId,
		BuyerId:     order.BuyerId,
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
func MarketplaceOrderUsable(state *MarketplaceOrderState, now int64) bool {
	if state == nil {
		return false
	}
	return state.Status == constant.MarketplaceOrderStatusActive && state.ExpiredTime > now
}
