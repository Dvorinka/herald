package feedback

import "testing"

func TestMachineKind(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0": "apple",
		"Mozilla/5.0 (Windows NT 10.0) GoogleImageProxy":     "gmail",
		"Mozilla/5.0 (compatible; ExampleBot/1.0)":           "generic",
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36": "",
		"": "generic",
	}
	for ua, want := range cases {
		if got := MachineKind(ua); got != want {
			t.Errorf("MachineKind(%q) = %q, want %q", ua, got, want)
		}
	}
}

func TestMarkProviderMachineExplicitWins(t *testing.T) {
	data := map[string]any{}
	MarkProviderMachine(data, "Mozilla/5.0 (X11; Linux x86_64)", "apple")
	if data["bot"] != true || data["machine_kind"] != "apple" {
		t.Fatalf("data = %+v", data)
	}
	data = map[string]any{}
	MarkProviderMachine(data, "Mozilla/5.0 (X11; Linux x86_64)", nil)
	if data["bot"] != false {
		t.Fatalf("human data = %+v", data)
	}
	if _, ok := data["machine_kind"]; ok {
		t.Fatalf("human data should not include machine_kind: %+v", data)
	}
}

func TestProviderParsersNormalizeMachineFlags(t *testing.T) {
	mg, ok, err := ParseMailgunEvent(mailgunPayload("opened", `"user-agent":"Mozilla/5.0","client-info":{"bot":"apple","client-os":"iOS"}`))
	if err != nil || !ok || len(mg) != 1 {
		t.Fatalf("mailgun parse ok=%v err=%v events=%v", ok, err, mg)
	}
	if mg[0].Data["bot"] != true || mg[0].Data["machine_kind"] != "apple" || mg[0].Data["client_os"] != "iOS" {
		t.Fatalf("mailgun data = %+v", mg[0].Data)
	}

	sg, ok, err := ParseSendGridEvents(sendgridPayload("open", `"useragent":"Mozilla/5.0 (compatible; Monitor/1.0)","sg_machine_open":true`))
	if err != nil || !ok || len(sg) != 1 {
		t.Fatalf("sendgrid parse ok=%v err=%v events=%v", ok, err, sg)
	}
	if sg[0].Data["bot"] != true || sg[0].Data["machine_kind"] != "generic" {
		t.Fatalf("sendgrid data = %+v", sg[0].Data)
	}

	pm, ok, err := ParsePostmarkEvent([]byte(`{"RecordType":"Open","Recipient":"a@example.com","MessageID":"pm1","Tag":"em_1","UserAgent":"Mozilla/5.0"}`))
	if err != nil || !ok || len(pm) != 1 {
		t.Fatalf("postmark parse ok=%v err=%v events=%v", ok, err, pm)
	}
	if pm[0].Data["bot"] != true || pm[0].Data["machine_kind"] != "apple" {
		t.Fatalf("postmark data = %+v", pm[0].Data)
	}

	rs, ok, err := ParseResendEvent([]byte(`{"type":"email.opened","data":{"email_id":"re_1","to":["a@example.com"],"open":{"userAgent":"Mozilla/5.0 (compatible; ExampleBot/1.0)"}}}`), "svix-1")
	if err != nil || !ok || len(rs) != 1 {
		t.Fatalf("resend parse ok=%v err=%v events=%v", ok, err, rs)
	}
	if rs[0].Data["bot"] != true || rs[0].Data["machine_kind"] != "generic" {
		t.Fatalf("resend data = %+v", rs[0].Data)
	}
}
