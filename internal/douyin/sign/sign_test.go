package sign

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// fixedRand 依次回放上游脚本使用的同一随机序列，用于逐字节对拍。
type fixedRand struct {
	seq []float64
	i   int
}

func (r *fixedRand) Float64() float64 { v := r.seq[r.i%len(r.seq)]; r.i++; return v }

// upstreamVectors 由 Douyin_TikTok_Download_API 的 Python 实现在固定随机序列下生成。
type upstreamVectors struct {
	Seq []float64 `json:"seq"`
	SM3 []struct {
		In  string `json:"in"`
		Hex string `json:"hex"`
	} `json:"sm3"`
	ABogus []struct {
		UA, Q, Info, V string
		Now            int64
	} `json:"abogus"`
	Request []struct {
		Params  [][2]string       `json:"params"`
		UA      string            `json:"ua"`
		Now     int64             `json:"now"`
		Cookies map[string]string `json:"cookies"`
		Query   string            `json:"query"`
		Headers map[string]string `json:"headers"`
	} `json:"request"`
}

func loadVectors(t *testing.T) upstreamVectors {
	t.Helper()
	raw, err := os.ReadFile("testdata/upstream_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v upstreamVectors
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSM3MatchesUpstream(t *testing.T) {
	for _, c := range loadVectors(t).SM3 {
		if got := hex.EncodeToString(SM3([]byte(c.In))); got != c.Hex {
			t.Fatalf("SM3(%q)=%s，期望 %s", c.In, got, c.Hex)
		}
	}
}

func TestABogusMatchesUpstream(t *testing.T) {
	v := loadVectors(t)
	for _, c := range v.ABogus {
		got, err := ABogus{UserAgent: c.UA, BrowserInfo: c.Info, Rand: &fixedRand{seq: v.Seq}}.Value(c.Q, "", c.Now)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.V {
			t.Fatalf("a_bogus 不一致\nUA=%s\nquery=%s\n得到 %s\n期望 %s", c.UA, c.Q, got, c.V)
		}
	}
}

func TestSignRequestMatchesUpstream(t *testing.T) {
	v := loadVectors(t)
	for _, c := range v.Request {
		params := make([]Pair, len(c.Params))
		for i, p := range c.Params {
			params[i] = Pair{p[0], p[1]}
		}
		signed, err := SignRequest(params, c.UA, "", c.Cookies, time.UnixMilli(c.Now), &fixedRand{seq: v.Seq})
		if err != nil {
			t.Fatal(err)
		}
		if signed.Query != c.Query {
			t.Fatalf("签名查询不一致\n得到 %s\n期望 %s", signed.Query, c.Query)
		}
		for k, want := range c.Headers {
			if signed.Headers[k] != want {
				t.Fatalf("签名头 %s=%s，期望 %s", k, signed.Headers[k], want)
			}
		}
		if !signed.WebSigned {
			t.Fatal("配置 UIFID 时必须附加 web 签名")
		}
	}
}

// 缺少 UIFID 时不伪造访客签名，受保护接口的拒绝原因交给调用方分类。
func TestSignRequestWithoutUIFID(t *testing.T) {
	signed, err := SignRequest([]Pair{{"aweme_id", "1"}}, "Mozilla/5.0 Chrome/130.0.0.0", "", map[string]string{}, time.UnixMilli(1796814655995), &fixedRand{seq: []float64{0.5}})
	if err != nil {
		t.Fatal(err)
	}
	if signed.WebSigned || len(signed.Headers) != 0 {
		t.Fatalf("不应附加 web 签名：%+v", signed)
	}
}
