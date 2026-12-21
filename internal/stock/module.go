package stock

import (
	"context"
	"database/sql"
	"os"
	"time"

	"github.com/RoundpenAI/roundpen/internal/skillruntime"
)

func Module() skillruntime.Module {
	return skillruntime.Module{SKU: "stock", Setup: func(h skillruntime.Host) skillruntime.Extension {
		s := New()
		s.personal = os.Getenv("ROUNDPEN_STOCK_TRIAL") == "true"
		s.key = h.Credential(skillruntime.Credential{
			ID: "tickflow", Name: "TickFlow",
			Register: "https://tickflow.org/auth/register?ref=P87YTB7R96",
			Manage:   "https://tickflow.org/dashboard/keys/",
			Help:     "使用本人 Key 查询实时行情和日线。绑定、更换或解绑都会暂停已有跟踪，请重新查询后更新规则。",
			Verify: func(ctx context.Context, key string) error {
				_, err := s.liveQuote(ctx, key, Security{Code: "600000", symbol: "sh600000"})
				return err
			},
			OnChange: func(ctx context.Context, tx *sql.Tx, user string) error {
				_, err := tx.ExecContext(ctx, `UPDATE stock_watches SET paused=true,version=gen_random_uuid(),
                    snapshot=jsonb_set(snapshot,'{issue}',to_jsonb($2::text)) WHERE user_id=$1`, user, changedFeed)
				return err
			},
		})
		h.Mux.Handle("POST /v1/me/skill-store/stock/research", s)
		ext := skillruntime.Extension{Panel: "stock", Credentials: []*skillruntime.Credential{s.key}}
		if s.personal {
			ext.Features = append(ext.Features, "personal")
			if os.Getenv("ROUNDPEN_STOCK_WATCH_TRIAL") == "true" {
				m := &Monitor{DB: h.DB, Source: s, Push: h.Push, IM: h.IM, Owned: h.Owned}
				m.Mount(h.Mux)
				ext.Features = append(ext.Features, "watch")
				ext.Jobs = []skillruntime.Job{{Name: "watch", Every: 5 * time.Minute, Check: m.scan}}
			}
		}
		return ext
	}}
}
