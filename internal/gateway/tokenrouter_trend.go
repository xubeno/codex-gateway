// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// TokenRouter b962b1d58ec1e2488113f82d41abb6f4675fb958
// backend/internal/usage/{log_types.go,postgres/usage_log_repo_trend.go}
// 2026-12-25: Adapted APIKeyUsageTrendPoint and the daily query for local
// SQLite rollups. Include all keys, distinguish missing usage, fill idle days.

package gateway

import (
	"database/sql"
	"fmt"
	"slices"
	"time"
)

// APIKeyUsageTrendPoint belongs to a key or the whole report. Its total
// already includes cached input and reasoning, each counted exactly once.
type APIKeyUsageTrendPoint struct {
	Date         string
	Requests     int64
	Tokens       int64
	TokenSamples int64
}

func apiKeyUsageTrend(tx *sql.Tx, today time.Time, days int, groups map[keyIdentity]*KeyUsage) ([]APIKeyUsageTrendPoint, error) {
	empty := make([]APIKeyUsageTrendPoint, days)
	index := make(map[string]int, days)
	for i := range empty {
		date := today.AddDate(0, 0, i+1-days).Format(time.DateOnly)
		empty[i].Date = date
		index[date] = i
	}
	all := slices.Clone(empty)
	rows, err := tx.Query(`
		SELECT day, key_id, keyname, SUM(requests), SUM(tokens), SUM(token_samples)
		FROM usage_daily
		WHERE day BETWEEN ? AND ?
		GROUP BY day, key_id, keyname
		ORDER BY day ASC`, empty[0].Date, empty[days-1].Date)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var row APIKeyUsageTrendPoint
		var key keyIdentity
		if err := rows.Scan(&row.Date, &key.id, &key.name, &row.Requests, &row.Tokens, &row.TokenSamples); err != nil {
			return nil, err
		}
		i, ok := index[row.Date]
		group := groups[key]
		if !ok || group == nil {
			return nil, fmt.Errorf("用量记录的日期或密钥与统计范围不符")
		}
		if group.Trend == nil {
			group.Trend = slices.Clone(empty)
		}
		group.Trend[i] = row
		all[i].Requests += row.Requests
		all[i].Tokens += row.Tokens
		all[i].TokenSamples += row.TokenSamples
	}
	return all, rows.Err()
}
