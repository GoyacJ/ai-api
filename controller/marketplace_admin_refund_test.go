/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package controller

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAdminRefundRecoversRollbackDamagedOrder drives the admin refund endpoint,
// which is the only route an operator can use to act on the rollback damage the
// startup check reports. The service-level recovery is covered elsewhere; what
// matters here is that the HTTP path actually reaches it, because a remedy nobody
// can invoke is not a remedy.
func TestAdminRefundRecoversRollbackDamagedOrder(t *testing.T) {
	setupMarketplaceSellerTest(t)
	// The refund closes the order, disables its dedicated key, and records an audit.
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.AuditLog{}))

	buyer := &model.User{
		Username: "damaged-buyer", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, AffCode: "DMGBUYER", Quota: 100000,
	}
	require.NoError(t, model.DB.Create(buyer).Error)

	// The shape a rolled-back process writes: paid, but granting nothing in any unit.
	order := &model.MarketplaceOrder{
		ListingId: 1, BuyerId: buyer.Id, SellerId: 1, TokenId: 900001,
		Mode: constant.MarketplacePackageModeTokens, PackageSnapshot: `{}`, ModelsSnapshot: `[]`,
		TotalQuota: 0, RemainQuota: 0, TotalTokens: 0, RemainingTokens: 0, UsedTokens: 0,
		PaidQuota: 5000, Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, model.DB.Create(order).Error)

	before, err := model.GetUserQuota(buyer.Id, false)
	require.NoError(t, err)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		"/api/marketplace/admin/orders/"+strconv.Itoa(order.Id)+"/refund", "", 1)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(order.Id)}}
	AdminRefundMarketplaceOrder(ctx)

	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var body struct {
		Data struct {
			RefundQuota int64 `json:"refund_quota"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
	assert.EqualValues(t, 5000, body.Data.RefundQuota,
		"the endpoint must return the full price for a rollback-damaged order")

	after, err := model.GetUserQuota(buyer.Id, false)
	require.NoError(t, err)
	assert.Equal(t, before+5000, after,
		"the operator-visible remedy must actually make the buyer whole")

	refunded, err := model.GetMarketplaceOrderById(order.Id)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, refunded.Status)

	// The recovery must be recorded for audit, since it moves real money.
	var audits []model.AuditLog
	require.NoError(t, model.DB.Where("action = ?", "marketplace.order.admin_refund").Find(&audits).Error)
	require.NotEmpty(t, audits, "an admin refund must leave an audit record")
	assert.Contains(t, audits[0].Content, fmt.Sprintf("order=%d", order.Id))
}

// TestAdminRefundDoesNotOverpayAHealthyOrder guards the endpoint's blast radius:
// the ordinary formula must still apply to a normal order, and the rollback
// recovery must not be reachable for one. Paying a healthy order in full would
// hand the buyer money for usage they consumed.
func TestAdminRefundDoesNotOverpayAHealthyOrder(t *testing.T) {
	setupMarketplaceSellerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}))

	buyer := &model.User{
		Username: "healthy-buyer", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, AffCode: "HLTHBUYER", Quota: 100000,
	}
	require.NoError(t, model.DB.Create(buyer).Error)

	// A normal quota order that has been partly consumed: the formula applies.
	order := &model.MarketplaceOrder{
		ListingId: 1, BuyerId: buyer.Id, SellerId: 1, TokenId: 900002,
		Mode: constant.MarketplacePackageModeQuota, PackageSnapshot: `{}`, ModelsSnapshot: `[]`,
		TotalQuota: 10000, RemainQuota: 5000, UsedQuota: 5000, PaidQuota: 10000,
		Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, model.DB.Create(order).Error)
	require.NoError(t, model.DB.Create(&model.MarketplaceSellerBalance{
		UserId: 1, Pending: 10000,
	}).Error)

	before, err := model.GetUserQuota(buyer.Id, false)
	require.NoError(t, err)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		"/api/marketplace/admin/orders/"+strconv.Itoa(order.Id)+"/refund", "", 1)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(order.Id)}}
	AdminRefundMarketplaceOrder(ctx)

	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	after, err := model.GetUserQuota(buyer.Id, false)
	require.NoError(t, err)
	// floor(10000 x 5000 / 10000) = 5000, not the full 10000.
	assert.Equal(t, before+5000, after,
		"a partly consumed order must be refunded by the formula, not in full")
}
