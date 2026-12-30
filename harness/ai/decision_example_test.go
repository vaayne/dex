package ai_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

func ExampleProviderConfig_Decide() {
	run := func(p ai.ProviderConfig, model string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		answers, err := p.Decide(ctx, model, ai.DecisionInput{
			Text: "订单重复扣款，服务仍可用",
			Questions: map[string]ai.DecisionQuestion{
				"charge": {Instructions: "是否涉及收费？"},
				"team":   {Instructions: "归属团队？", Choices: map[string]string{"billing": "收费", "technical": "故障", "other": "其他"}},
				"impact": {Instructions: "影响等级？", Levels: []string{"低：无损失", "中：有损失但可用", "高：不可用"}},
			},
		})
		if err != nil {
			return err
		}
		for name, a := range answers {
			if a.Refused {
				fmt.Println(name, "refused")
				continue
			}
			switch name {
			case "charge":
				fmt.Println(name, *a.Probability)
			case "team":
				fmt.Println(name, a.Choice, a.Probabilities)
			case "impact":
				fmt.Println(name, *a.Score, a.Probabilities)
			}
			if a.Confidence != nil {
				fmt.Println(name, "confidence", *a.Confidence)
			}
		}
		return nil
	}
	// Use a local fixture so the example needs no account.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, named) }))
	defer server.Close()
	if err := run(ai.ProviderConfig{DirectoryID: "google", BaseURL: server.URL + "/v1beta", APIKey: "sample"}, "gemini-decision-2"); err != nil {
		fmt.Println(err)
	}
	// Unordered output:
	// charge 0.92
	// charge confidence 0.84
	// team billing map[billing:0.9 other:0.1 technical:0]
	// team confidence 0.85
	// impact 0.75 map[0:0.25 1:0.75 2:0]
	// impact confidence 0.6
}
