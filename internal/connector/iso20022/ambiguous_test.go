package iso20022

import (
	"bytes"
	"os"
	"testing"
)

func TestAmbiguousMessagesAreRefused(t *testing.T) {
	raw, err := os.ReadFile("../../../spec/vectors/iso20022/pacs008.xml")
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{"</CdtTrfTxInf>", "</CdtTrfTxInf><CdtTrfTxInf/>"},
		{"</EndToEndId>", "</EndToEndId><EndToEndId>X</EndToEndId>"},
		{"</EndToEndId>", "<x/>Y</EndToEndId>"},
		{"pacs.008.001", "pacs.009.001"},
		{"<EndToEndId>", "<EndToEndId> "},
		{"<EndToEndId>", "<EndToEndId x=\"1\">"},
		{"<EndToEndId>", "<EndToEndId xmlns=\"urn:other\">"},
		{"Ccy=\"TZS\"", "Ccy=\"TZS\" xmlns:x=\"urn:x\" x:Ccy=\"USD\""},
		{"Ccy=\"TZS\"", "xmlns:x=\"urn:x\" x:Ccy=\"TZS\""},
		{"<Document", "<!DOCTYPE Document><Document"},
		{"<?xml", "\ufeff<?xml"},
		{"UTF-8", "ISO-8859-1"},
		{"</Document>", "</Document><Document/>"},
		{"</Document>", "</Document>x"},
		{`Ccy="TZS"`, `Ccy="TZS" xmlns:Ccy="USD"`},
		{`Ccy="TZS"`, `xmlns:Ccy="USD"`},
		{`Ccy="TZS"`, `Ccy="TZS" xmlns:q="xmlns" q:Ccy="USD"`},
		{"</Document>", "</Document>&#32;"},
		{"</Document>", "</Document><![CDATA[]]>"},
		{"<Document", "<!doctype a><Document"},
		{"<?xml", " <?xml"},
		{"<?xml", "<?XML"},
		{"<GrpHdr>", "<GrpHdr><p:x/>"},
		{"T10:00:00Z", "T9:00:00Z"},
		{"<GrpHdr>", "<GrpHdr><!--\x00-->"},
		{"<MsgId>", "<MsgId>&#xD800;"},
		{"<MsgId>", "<MsgId>&#057343;"},
		{"<GrpHdr>", "<GrpHdr xmlns:-p=\"u\">"},
		{"<GrpHdr>", "<GrpHdr xmlns:p=\"a}\">"},
		{"<GrpHdr>", "<GrpHdr a=\"1\"b=\"2\">"},
		{"<GrpHdr>", "<GrpHdr p:a=\"1\">"},
		{"<GrpHdr>", "<GrpHdr a=\"1\" a=\"1\">"},
		{"<GrpHdr>", "<GrpHdr xmlns:xml=\"urn:z\">"},
		{"<GrpHdr>", "<GrpHdr><€/>"},
		{"<IBAN>", "<IBAN xmlns:p=\"urn:x\">"},
		{"<GrpHdr>", "<GrpHdr><?a b?>"},
		{"<RmtInf>", "<RmtInf></RmtInf><RmtInf>"},
		{"<?xml version=\"1.0\"", "<?xml version=\"1.0\" x=\"1\""},
		{"<?xml version=\"1.0\"", "<?xml"},
		{"<NbOfTxs>1<", "<NbOfTxs>01<"},
		{"<NbOfTxs>1<", "<NbOfTxs>+1<"},
	} {
		bad := bytes.Replace(raw, []byte(change[0]), []byte(change[1]), 1)
		if bytes.Equal(bad, raw) {
			t.Fatalf("%q is not in the sample", change[0])
		}
		if _, err := ParsePacs008(bad); err == nil {
			t.Errorf("accepted a message with %q", change[1])
		}
	}
}
