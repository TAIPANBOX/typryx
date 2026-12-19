package wardryxproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// The scanner is checked against encoding/json itself: for any body that is
// one JSON object, what it keeps must be what a decoder sees once the tool
// call's arguments are deleted, and what it says about the arguments must be
// what json.Compact says.

const testArgsCap = 64

// reference is the scanner's answer worked out with encoding/json.
func reference(t *testing.T, body []byte) scanResult {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("the fixture is not an object: %v", err)
	}
	res := scanResult{}
	if rc, ok := obj["tool_call"]; ok {
		var call map[string]json.RawMessage
		if json.Unmarshal(rc, &call) == nil && call != nil {
			for k, v := range call {
				if strings.EqualFold(k, "arguments") {
					res.SawArgs = true
					var c bytes.Buffer
					if err := json.Compact(&c, v); err != nil {
						t.Fatal(err)
					}
					if c.Len() > testArgsCap {
						res.Over = true
					} else {
						res.Args = c.Bytes()
					}
					delete(call, k)
				}
			}
			b, _ := json.Marshal(call)
			obj["tool_call"] = b
		}
	}
	res.Body, _ = json.Marshal(obj)
	return res
}

func sameJSON(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// gen writes a random JSON value with random whitespace and escapes.
func gen(rng *rand.Rand, depth int) string {
	ws := func() string { return []string{"", " ", "\n", "\t ", "  \r\n"}[rng.Intn(5)] }
	switch k := rng.Intn(7); {
	case depth > 3 || k == 0:
		return []string{"0", "-1.5e3", "true", "false", "null", "12345678901234567890"}[rng.Intn(6)]
	case k <= 2:
		return genString(rng)
	case k == 3:
		n := rng.Intn(4)
		parts := make([]string, n)
		for i := range parts {
			parts[i] = ws() + gen(rng, depth+1) + ws()
		}
		return "[" + strings.Join(parts, ",") + "]"
	default:
		n := rng.Intn(4)
		parts := make([]string, n)
		for i := range parts {
			parts[i] = ws() + genString(rng) + ws() + ":" + ws() + gen(rng, depth+1) + ws()
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
}

func genString(rng *rand.Rand) string {
	pieces := []string{"a", "é", `\"`, `\\`, `\n`, `\u00e9`, `\ud83d\ude00`, "<&>", " ", strings.Repeat("x", rng.Intn(80))}
	var b strings.Builder
	b.WriteByte('"')
	for n := rng.Intn(6); n > 0; n-- {
		b.WriteString(pieces[rng.Intn(len(pieces))])
	}
	b.WriteByte('"')
	return b.String()
}

func genBody(rng *rand.Rand) string {
	argKey := []string{`"arguments"`, `"Arguments"`, `"ARGUMENTS"`, `"\u0061rguments"`}[rng.Intn(4)]
	members := []string{`"agent_id":"agent://x/y"`, `"run_id":` + genString(rng), `"extra":` + gen(rng, 1)}
	call := []string{`"name":"t"`, `"target":` + genString(rng)}
	if rng.Intn(5) > 0 {
		call = append(call, argKey+" :\n"+gen(rng, 0))
	}
	if rng.Intn(3) == 0 {
		call = append(call, `"arguments_truncated":false`)
	}
	rng.Shuffle(len(call), func(i, j int) { call[i], call[j] = call[j], call[i] })
	members = append(members, `"tool_call" : { `+strings.Join(call, " ,\n ")+` }`)
	rng.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] })
	return "{ " + strings.Join(members, ",\n") + " }"
}

func TestTheScannerAgreesWithEncodingJSON(t *testing.T) {
	for seed := int64(1); seed <= 300; seed++ {
		rng := rand.New(rand.NewSource(seed))
		body := []byte(genBody(rng))
		got, err := scanDecide(bytes.NewReader(body), 1<<20, 1<<20, testArgsCap)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, body)
		}
		want := reference(t, body)
		if !sameJSON(got.Body, want.Body) {
			t.Fatalf("seed %d: body\n got %s\nwant %s\n  in %s", seed, got.Body, want.Body, body)
		}
		if got.SawArgs != want.SawArgs || got.Over != want.Over || !bytes.Equal(got.Args, want.Args) {
			t.Fatalf("seed %d: arguments saw %v/%v over %v/%v args %q/%q\n in %s",
				seed, got.SawArgs, want.SawArgs, got.Over, want.Over, got.Args, want.Args, body)
		}
	}
}

// A key too long to be a name the scanner looks for is copied whole, an
// escape straddling the point where it stops keeping the key included.
func TestTheScannerCopiesLongKeysWhole(t *testing.T) {
	for n := maxMatchedKeyBytes - 3; n <= maxMatchedKeyBytes+3; n++ {
		for _, tail := range []string{`\"`, `\\`, `\u00e9`, "z"} {
			key := strings.Repeat("k", n) + tail
			body := []byte(`{"` + key + `":1,"tool_call":{"` + key + `":2,"arguments":{"a":1},"name":"t"}}`)
			got, err := scanDecide(bytes.NewReader(body), 1<<20, 1<<20, testArgsCap)
			if err != nil {
				t.Fatalf("n=%d tail %q: %v", n, tail, err)
			}
			if want := reference(t, body); !sameJSON(got.Body, want.Body) || !bytes.Equal(got.Args, want.Args) {
				t.Fatalf("n=%d tail %q:\n got %s\nwant %s", n, tail, got.Body, want.Body)
			}
		}
	}
}

func TestTheScannerRefusesWhatIsNotOneBoundedObject(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		limit int64
		out   int
		want  error
	}{
		{"an array", `[1]`, 1 << 20, 1 << 20, errMalformed},
		{"two objects", `{} {}`, 1 << 20, 1 << 20, errMalformed},
		{"cut off in a string", `{"a":"bc`, 1 << 20, 1 << 20, errMalformed},
		{"cut off after a key", `{"a"`, 1 << 20, 1 << 20, errMalformed},
		{"a control character in a string", "{\"a\":\"\x01\"}", 1 << 20, 1 << 20, errMalformed},
		{"a key that is not a string", `{a:1}`, 1 << 20, 1 << 20, errMalformed},
		{"a missing colon", `{"a" 1}`, 1 << 20, 1 << 20, errMalformed},
		{"a bad separator", `{"a":1;"b":2}`, 1 << 20, 1 << 20, errMalformed},
		{"a bad array separator", `{"a":[1;2]}`, 1 << 20, 1 << 20, errMalformed},
		{"a value that is not one", `{"a":}`, 1 << 20, 1 << 20, errMalformed},
		{"nested past the bound", "{\"a\":" + strings.Repeat("[", maxScanDepth+1), 1 << 30, 1 << 30, errMalformed},
		{"empty", ``, 1 << 20, 1 << 20, errMalformed},
		{"an escape that is not one", `{"a":"\x"}`, 1 << 20, 1 << 20, errMalformed},
		{"a unicode escape that is not hex", `{"a":"\u12g4"}`, 1 << 20, 1 << 20, errMalformed},
		{"a cut-off true", `{"a":tru}`, 1 << 20, 1 << 20, errMalformed},
		{"a misspelt null", `{"a":nul}`, 1 << 20, 1 << 20, errMalformed},
		{"a word that is no literal", `{"a":trueish}`, 1 << 20, 1 << 20, errMalformed},
		{"a leading zero", `{"a":01}`, 1 << 20, 1 << 20, errMalformed},
		{"a bare minus", `{"a":-}`, 1 << 20, 1 << 20, errMalformed},
		{"a dot with no digits", `{"a":1.}`, 1 << 20, 1 << 20, errMalformed},
		{"an exponent with no digits", `{"a":1e+}`, 1 << 20, 1 << 20, errMalformed},
		{"a number with letters", `{"a":12ab}`, 1 << 20, 1 << 20, errMalformed},
		// Arguments the rule would drop are still read as JSON: the proxy does
		// not pass on a body wardryx would refuse as malformed.
		{"malformed arguments over the cap", `{"tool_call":{"name":"t","arguments":t` + strings.Repeat("r", 100) + `}}`, 1 << 20, 1 << 20, errMalformed},
		{"over the read limit", `{"a":"` + strings.Repeat("x", 100) + `"}`, 50, 1 << 20, errTooLarge},
		{"what is kept is over its limit", `{"a":"` + strings.Repeat("x", 100) + `"}`, 1 << 20, 50, errTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := scanDecide(strings.NewReader(c.body), c.limit, c.out, testArgsCap)
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
}

// Arguments far over the cap cost the scanner the cap, not their size.
func TestTheScannerKeepsNoMoreOfTheArgumentsThanTheCap(t *testing.T) {
	body := `{"tool_call":{"name":"t","arguments":{"k":"` + strings.Repeat("a", 1<<20) + `"}}}`
	got, err := scanDecide(strings.NewReader(body), 2<<20, 1<<10, testArgsCap)
	if err != nil {
		t.Fatal(err)
	}
	if !got.SawArgs || !got.Over || got.Args != nil || len(got.Body) > 64 {
		t.Fatalf("saw %v over %v args %d body %s", got.SawArgs, got.Over, len(got.Args), got.Body)
	}
}

// 200 seeded mutations: the scanner never panics, and whenever the mutated
// body is still one JSON object it agrees with encoding/json.
func TestTheScannerSurvivesHostileBytes(t *testing.T) {
	seedBody := []byte(genBody(rand.New(rand.NewSource(42))))
	for seed := int64(1); seed <= 200; seed++ {
		rng := rand.New(rand.NewSource(seed))
		b := append([]byte(nil), seedBody...)
		for n := 1 + rng.Intn(4); n > 0 && len(b) > 0; n-- {
			i := rng.Intn(len(b))
			switch rng.Intn(3) {
			case 0:
				b[i] = byte(rng.Intn(256))
			case 1:
				b = append(b[:i], b[i+1:]...)
			default:
				b = append(b[:i], append([]byte{byte(rng.Intn(256))}, b[i:]...)...)
			}
		}
		got, err := scanDecide(bytes.NewReader(b), 1<<20, 1<<20, testArgsCap)
		var obj map[string]json.RawMessage
		if json.Unmarshal(b, &obj) != nil || obj == nil {
			if err == nil && !json.Valid(b) {
				t.Fatalf("seed %d: a body that is not JSON was accepted\n%q", seed, b)
			}
			continue
		}
		if err != nil {
			t.Fatalf("seed %d: a valid object was refused: %v\n%s", seed, err, b)
		}
		if want := reference(t, b); !sameJSON(got.Body, want.Body) || got.Over != want.Over || !bytes.Equal(got.Args, want.Args) {
			t.Fatalf("seed %d: disagrees with encoding/json\n got %s\nwant %s", seed, got.Body, want.Body)
		}
	}
}

// A later tool_call replaces an earlier one whatever its value, as it does in
// the map the small-body path decodes, so arguments of a replaced call are not
// the arguments of the body.
func TestTheScannerTakesTheLastToolCallWhateverItIs(t *testing.T) {
	for _, later := range []string{`null`, `"x"`, `[1]`, `{"name":"u"}`} {
		body := `{"tool_call":{"name":"t","arguments":{"a":1}},"tool_call":` + later + `}`
		got, err := scanDecide(strings.NewReader(body), 1<<20, 1<<20, testArgsCap)
		if err != nil {
			t.Fatalf("%s: %v", later, err)
		}
		if got.SawArgs || got.Args != nil {
			t.Fatalf("later tool_call %s: the replaced call's arguments were kept (saw %v, args %s)", later, got.SawArgs, got.Args)
		}
	}
}

func TestLabelValuesAreEscaped(t *testing.T) {
	if got := escapeLabel("a\"b\\c\nd"); got != `a\"b\\c\nd` {
		t.Fatalf("got %s", got)
	}
}

// richBody holds every kind of value the scanner copies: numbers in each
// form, literals, escapes in strings and keys, empty and nested containers,
// keys too long to be matched, and a tool call whose arguments are taken out.
var richBody = `{"agent_id":"agent://x/y","n":[0,-0.5e+10,1E5,12.25,-7],"lit":[true,false,null],` +
	`"s":"aé\n\/\"\\b","e":{},"a":[],"` + strings.Repeat("k", 70) + `é":1,` +
	`"tool_call":{"name":"t","target":"s3://b","` + strings.Repeat("q", 70) + `":[[],{}],` +
	`"arguments":{"x":[1,{"y":"zé"}],"t":true,"f":false,"z":null,"d":-1.5e-3}},"tail":0}`

// Whatever byte the kept body would cross its limit at, the scanner stops
// with errTooLarge, and at exactly its length it succeeds.
func TestTheScannerStopsAtItsOutputLimitAtEveryByte(t *testing.T) {
	full, err := scanDecide(strings.NewReader(richBody), 1<<20, 1<<20, testArgsCap)
	if err != nil {
		t.Fatal(err)
	}
	if want := reference(t, []byte(richBody)); !sameJSON(full.Body, want.Body) || !bytes.Equal(full.Args, want.Args) {
		t.Fatalf("the rich body disagrees with encoding/json:\n got %s\nwant %s", full.Body, want.Body)
	}
	for limit := 0; limit < len(full.Body); limit++ {
		if _, err := scanDecide(strings.NewReader(richBody), 1<<20, limit, testArgsCap); !errors.Is(err, errTooLarge) {
			t.Fatalf("output limit %d of %d: got %v, want errTooLarge", limit, len(full.Body), err)
		}
	}
	if _, err := scanDecide(strings.NewReader(richBody), 1<<20, len(full.Body), testArgsCap); err != nil {
		t.Fatalf("at exactly its length: %v", err)
	}
}

// A body cut off at any byte is malformed, never a shorter body that passes.
func TestTheScannerRefusesABodyCutOffAtAnyByte(t *testing.T) {
	for i := 0; i < len(richBody); i++ {
		if _, err := scanDecide(strings.NewReader(richBody[:i]), 1<<20, 1<<20, testArgsCap); !errors.Is(err, errMalformed) {
			t.Fatalf("cut at %d (%q): got %v, want errMalformed", i, richBody[max(0, i-10):i], err)
		}
	}
}

// The scanner finds the tool call under a key that differs from "tool_call"
// only in letter case, as wardryx reads it (typryx#55).
func TestTheScannerFindsAToolCallKeyInAnotherLetterCase(t *testing.T) {
	body := []byte(`{"agent_id":"a","Tool_CALL":{"name":"n","arguments":{"k":1}}}`)
	got, err := scanDecide(bytes.NewReader(body), 1<<20, 1<<20, testArgsCap)
	if err != nil {
		t.Fatal(err)
	}
	if !got.SawArgs || string(got.Args) != `{"k":1}` {
		t.Fatalf("SawArgs %v args %q, want the arguments of the Tool_CALL object", got.SawArgs, got.Args)
	}
}
