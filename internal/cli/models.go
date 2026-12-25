package cli

import (
	"github.com/MichinaoShimizu/kiroku/internal/core"
	"github.com/MichinaoShimizu/kiroku/internal/report"
)

// modelDays は、画面の「モデル」で自分の使い方を数える日数（画面の今日から遡る）。
const modelDays = 30

// modelsMeta は、画面の「モデル」に入れるもの：料金表から作ったモデルの一覧と、日とモデルごとの使い方
// （いちばん新しい記録の日から modelDays+1 日前まで。直近 modelDays 日は画面が自分の時計で選ぶ）。
// 履歴から入るのはモデル ID と数だけ（画面はどれも esc を通して出す）。
func modelsMeta(data []*core.Session) map[string]any {
	return modelsIn(report.ModelDays(data, modelDays+1))
}

func modelsIn(use []report.ModelUse) map[string]any {
	return map[string]any{"days": modelDays, "catalog": core.ModelCatalog(), "use": use}
}
