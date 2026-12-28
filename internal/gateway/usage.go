package gateway

import (
	"cmp"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// Keep exact sums and per-field sample counts. A missing upstream field
// is different from an explicit zero, including for a cache miss.
type UsageRow struct {
	KeyID                                                                     int64
	Key, Model, Last                                                          string
	Requests, Success, Millis                                                 int64
	Tokens, Input, Output, Cached, Reasoning                                  int64
	TokenSamples, InputSamples, OutputSamples, CacheSamples, ReasoningSamples int64
	CacheInput                                                                int64
	CacheRate, AverageMillis                                                  *float64
}

type KeyUsage struct {
	Summary     UsageRow
	Models      []UsageRow
	Mask, State string
	Trend       []APIKeyUsageTrendPoint
}

type UsageReport struct {
	Summary              UsageRow
	Keys                 []KeyUsage
	Trend                []APIKeyUsageTrendPoint
	UnattributedRequests int64
}

type keyIdentity struct {
	id   int64
	name string
}

// A v0 database kept a key name but no stable ID. Backfill only retained
// detail rows, never guess which live key originally owned that name.
func (s *Store) migrateUsage() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 1 {
		return errors.New("当前数据库来自更新版本的网关")
	}
	if version == 1 {
		return tx.Commit()
	}
	_, err = tx.Exec(`
 ALTER TABLE logs ADD COLUMN key_id INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE logs ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT -1;
 ALTER TABLE logs ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT -1;
 ALTER TABLE logs ADD COLUMN cached_tokens INTEGER NOT NULL DEFAULT -1;
 ALTER TABLE logs ADD COLUMN reasoning_tokens INTEGER NOT NULL DEFAULT -1;
 CREATE TABLE usage_daily (
   day TEXT NOT NULL, key_id INTEGER NOT NULL, keyname TEXT NOT NULL, model TEXT NOT NULL,
   last_used TEXT NOT NULL, requests INTEGER NOT NULL, success INTEGER NOT NULL,
   millis INTEGER NOT NULL, tokens INTEGER NOT NULL, token_samples INTEGER NOT NULL,
   input INTEGER NOT NULL DEFAULT 0, input_samples INTEGER NOT NULL DEFAULT 0,
   output INTEGER NOT NULL DEFAULT 0, output_samples INTEGER NOT NULL DEFAULT 0,
   reasoning INTEGER NOT NULL DEFAULT 0, reasoning_samples INTEGER NOT NULL DEFAULT 0,
   cached INTEGER NOT NULL DEFAULT 0, cache_input INTEGER NOT NULL DEFAULT 0,
   cache_samples INTEGER NOT NULL DEFAULT 0,
   hits INTEGER NOT NULL DEFAULT 0, -- reserved for compatibility with the first v1 schema
   PRIMARY KEY(day,key_id,keyname,model)
 ) WITHOUT ROWID;
 INSERT INTO usage_daily(day,key_id,keyname,model,last_used,requests,success,millis,tokens,token_samples)
 SELECT substr(stamp,1,10),0,coalesce(keyname,''),coalesce(model,''),max(stamp),
        count(*),sum(coalesce(status,0)=200),sum(coalesce(millis,0)),
        sum(max(coalesce(tokens,0),0)),sum(coalesce(tokens,-1)>=0)
 FROM logs GROUP BY 1,2,3,4;
 PRAGMA user_version=1;`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// The rollup is committed with the request and is independent of clear/trim.
// Only requests with a usable (cached,input) pair contribute to either side
// of the ratio. A retry before output never calls this function separately.
func accumulateUsage(tx *sql.Tx, r Record, at time.Time) error {
	var cached, base int64
	if r.Input > 0 && r.Cached >= 0 && r.Cached <= r.Input {
		cached, base = r.Cached, r.Input
	}
	_, err := tx.Exec(`INSERT INTO usage_daily
 (day,key_id,keyname,model,last_used,requests,success,millis,tokens,token_samples,
  input,input_samples,output,output_samples,reasoning,reasoning_samples,cached,cache_input,cache_samples)
 VALUES(?,?,?,?,?,1,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(day,key_id,keyname,model) DO UPDATE SET
   last_used=max(last_used,excluded.last_used),
   requests=requests+1,success=success+excluded.success,millis=millis+excluded.millis,
   tokens=tokens+excluded.tokens,token_samples=token_samples+excluded.token_samples,
   input=input+excluded.input,input_samples=input_samples+excluded.input_samples,
   output=output+excluded.output,output_samples=output_samples+excluded.output_samples,
   reasoning=reasoning+excluded.reasoning,reasoning_samples=reasoning_samples+excluded.reasoning_samples,
   cached=cached+excluded.cached,cache_input=cache_input+excluded.cache_input,
   cache_samples=cache_samples+excluded.cache_samples`,
		at.Format(time.DateOnly), r.KeyID, r.Key, r.Model, at.Format(time.DateTime),
		r.Status == 200, r.Millis, max(r.Tokens, 0), r.Tokens >= 0, max(r.Input, 0), r.Input >= 0,
		max(r.Output, 0), r.Output >= 0, max(r.Reasoning, 0), r.Reasoning >= 0, cached, base, base > 0)
	return err
}

// Usage returns per-key, per-model totals for local calendar days including
// today. A zero day count includes all available history.
func (s *Store) Usage(days int) ([]UsageRow, error) {
	return queryUsage(s.db, days, time.Now())
}

func queryUsage(db queryer, days int, today time.Time) ([]UsageRow, error) {
	first := ""
	switch days {
	case 0:
	case 1, 7, 30:
		first = today.AddDate(0, 0, 1-days).Format(time.DateOnly)
	default:
		return nil, errors.New("不支持的统计范围")
	}
	rows, err := db.Query(`SELECT key_id,keyname,model,max(last_used),
   sum(requests),sum(success),sum(millis),sum(tokens),sum(token_samples),
   sum(input),sum(input_samples),sum(output),sum(output_samples),
   sum(reasoning),sum(reasoning_samples),sum(cached),sum(cache_input),sum(cache_samples)
 FROM usage_daily WHERE day BETWEEN ? AND ? GROUP BY key_id,keyname,model
 ORDER BY sum(tokens) DESC, sum(requests) DESC, model, key_id`, first, today.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []UsageRow{}
	for rows.Next() {
		var row UsageRow
		if err := rows.Scan(&row.KeyID, &row.Key, &row.Model, &row.Last, &row.Requests, &row.Success, &row.Millis,
			&row.Tokens, &row.TokenSamples, &row.Input, &row.InputSamples, &row.Output, &row.OutputSamples,
			&row.Reasoning, &row.ReasoningSamples, &row.Cached, &row.CacheInput, &row.CacheSamples); err != nil {
			return nil, err
		}
		row.rates()
		result = append(result, row)
	}
	return result, rows.Err()
}

func (r *UsageRow) rates() {
	r.CacheRate = cacheHitRateFloatPtr(r.CacheInput, r.Cached)
	r.AverageMillis = weightedAverageFloatPtr(float64(r.Millis), r.Requests)
}
func (r *UsageRow) add(row UsageRow) {
	r.Requests += row.Requests
	r.Success += row.Success
	r.Millis += row.Millis
	r.Tokens += row.Tokens
	r.Input += row.Input
	r.Output += row.Output
	r.Reasoning += row.Reasoning
	r.Cached += row.Cached
	r.CacheInput += row.CacheInput
	r.TokenSamples += row.TokenSamples
	r.InputSamples += row.InputSamples
	r.OutputSamples += row.OutputSamples
	r.CacheSamples += row.CacheSamples
	r.ReasoningSamples += row.ReasoningSamples
	r.Last = max(r.Last, row.Last)
}

func (s *Store) Report(days int) (UsageReport, error) {
	var report UsageReport
	// A request can finish while a report is loading. Read keys, daily
	// points and totals in one snapshot with the same local day boundary.
	tx, err := s.db.Begin()
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	today := time.Now()
	rows, err := queryUsage(tx, days, today)
	if err != nil {
		return report, err
	}
	keys, err := queryKeys(tx)
	if err != nil {
		return report, err
	}
	// Old global day totals sometimes included requests whose logs had
	// already expired. Never attribute those requests to a guessed key.
	first := ""
	if days > 0 {
		first = today.AddDate(0, 0, 1-days).Format(time.DateOnly)
	}
	err = tx.QueryRow(`SELECT coalesce(sum(max(0, d.requests -
  (SELECT coalesce(sum(u.requests),0) FROM usage_daily u WHERE u.day=d.day))),0)
  FROM daily d WHERE d.day BETWEEN ? AND ?`, first, today.Format(time.DateOnly)).Scan(&report.UnattributedRequests)
	if err != nil {
		return report, err
	}
	groups := make(map[keyIdentity]*KeyUsage)
	for _, k := range keys {
		group := &KeyUsage{Summary: UsageRow{KeyID: k.ID, Key: k.Name}, Mask: k.Mask, State: "enabled"}
		if !k.Enabled {
			group.State = "disabled"
		}
		groups[keyIdentity{k.ID, k.Name}] = group
	}
	for _, row := range rows {
		id := keyIdentity{row.KeyID, row.Key}
		group := groups[id]
		if group == nil {
			group = &KeyUsage{Summary: UsageRow{KeyID: row.KeyID, Key: row.Key}, State: "archived"}
			if row.KeyID == 0 {
				group.State = "legacy"
			}
			groups[id] = group
		}
		group.Models = append(group.Models, row)
		group.Summary.add(row)
		report.Summary.add(row)
	}
	if (days == 7 || days == 30) && len(rows) != 0 {
		report.Trend, err = apiKeyUsageTrend(tx, today, days, groups)
		if err != nil {
			return UsageReport{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return UsageReport{}, err
	}
	report.Summary.rates()
	report.Keys = make([]KeyUsage, 0, len(groups))
	for _, group := range groups {
		group.Summary.rates()
		report.Keys = append(report.Keys, *group)
	}
	slices.SortFunc(report.Keys, func(a, b KeyUsage) int {
		return cmp.Or(cmp.Compare(b.Summary.Tokens, a.Summary.Tokens),
			cmp.Compare(b.Summary.Requests, a.Summary.Requests), cmp.Compare(a.Summary.KeyID, b.Summary.KeyID),
			cmp.Compare(a.Summary.Key, b.Summary.Key))
	})
	return report, nil
}
