package iso20022

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"regexp"
	"strings"
	"unicode/utf8"
)

type amountXML struct {
	Currency string `xml:"Ccy,attr"`
	Value    string `xml:",chardata"`
}

type partyXML struct {
	Name   string            `xml:"Nm"`
	Postal *postalAddressXML `xml:"PstlAdr,omitempty"`
}

type postalAddressXML struct {
	Country string `xml:"Ctry"`
}

func (p partyXML) country() string {
	if p.Postal == nil {
		return ""
	}
	return p.Postal.Country
}

func newPartyXML(name, country string) partyXML {
	p := partyXML{Name: name}
	if country != "" {
		p.Postal = &postalAddressXML{Country: country}
	}
	return p
}

type accountXML struct {
	IBAN string `xml:"Id>IBAN"`
}

type agentXML struct {
	BIC string `xml:"FinInstnId>BICFI"`
}

type groupHeaderXML struct {
	MessageID  string `xml:"MsgId"`
	CreatedAt  string `xml:"CreDtTm"`
	Count      int    `xml:"NbOfTxs"`
	ControlSum string `xml:"CtrlSum,omitempty"`
}

type remittanceXML struct {
	Unstructured []string `xml:"Ustrd"` // only the first line is read
}

type pacsDocument struct {
	XMLName xml.Name `xml:"Document"`
	Xmlns   string   `xml:"xmlns,attr,omitempty"`
	Body    pacsBody `xml:"FIToFICstmrCdtTrf"`
}

type pacsBody struct {
	Header groupHeaderXML `xml:"GrpHdr"`
	Tx     []pacsTx       `xml:"CdtTrfTxInf"`
}

type pacsTx struct {
	PaymentID struct {
		EndToEndID string `xml:"EndToEndId"`
	} `xml:"PmtId"`
	Amount        amountXML      `xml:"IntrBkSttlmAmt"`
	Debtor        partyXML       `xml:"Dbtr"`
	DebtorAccount accountXML     `xml:"DbtrAcct"`
	DebtorAgent   agentXML       `xml:"DbtrAgt"`
	Creditor      partyXML       `xml:"Cdtr"`
	CreditorAcct  accountXML     `xml:"CdtrAcct"`
	CreditorAgent agentXML       `xml:"CdtrAgt"`
	Remittance    *remittanceXML `xml:"RmtInf,omitempty"`
}

// BuildPacs008 renders a pacs.008 customer credit transfer.
func BuildPacs008(t Transfer) ([]byte, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	doc := pacsDocument{Xmlns: Pacs008Namespace, Body: pacsBody{
		Header: groupHeaderXML{MessageID: t.MessageID, CreatedAt: t.CreatedAt, Count: 1},
		Tx: []pacsTx{{
			PaymentID: struct {
				EndToEndID string `xml:"EndToEndId"`
			}{EndToEndID: t.EndToEndID},
			Amount:        amountXML{Currency: t.Amount.Currency, Value: t.Amount.Value},
			Debtor:        newPartyXML(t.Debtor.Name, t.Debtor.Country),
			DebtorAccount: accountXML{IBAN: t.Debtor.Account},
			DebtorAgent:   agentXML{BIC: t.Debtor.Agent},
			Creditor:      newPartyXML(t.Creditor.Name, t.Creditor.Country),
			CreditorAcct:  accountXML{IBAN: t.Creditor.Account},
			CreditorAgent: agentXML{BIC: t.Creditor.Agent},
			Remittance:    remittance(t.Remittance),
		}},
	}}
	return marshal(doc)
}

// once lists the elements a payment is read from. Each may appear once under its
// parent; a second one would let two parsers pay different accounts.
var once = map[string]bool{
	"FIToFICstmrCdtTrf": true, "CstmrCdtTrfInitn": true, "GrpHdr": true, "PmtInf": true,
	"CdtTrfTxInf": true, "MsgId": true, "CreDtTm": true, "NbOfTxs": true, "CtrlSum": true,
	"PmtId": true, "EndToEndId": true, "IntrBkSttlmAmt": true, "Amt": true, "InstdAmt": true,
	"Dbtr": true, "DbtrAcct": true, "DbtrAgt": true, "Cdtr": true, "CdtrAcct": true,
	"CdtrAgt": true, "Id": true, "IBAN": true, "FinInstnId": true, "BICFI": true,
	"Nm": true, "PstlAdr": true, "Ctry": true, "RmtInf": true,
}

// leaves hold text only. A child element inside one would split its text, and
// parsers disagree on which part is the value.
var leaves = map[string]bool{
	"MsgId": true, "CreDtTm": true, "NbOfTxs": true, "CtrlSum": true, "EndToEndId": true,
	"IntrBkSttlmAmt": true, "InstdAmt": true, "IBAN": true, "BICFI": true, "Nm": true,
	"Ctry": true, "Ustrd": true,
}

// xmlDeclaration is the only form accepted. Parsers disagree on malformed ones.
var xmlDeclaration = regexp.MustCompile(`^<\?xml[ \t\r\n]+version[ \t\r\n]*=[ \t\r\n]*("1\.0"|'1\.0')` +
	`([ \t\r\n]+encoding[ \t\r\n]*=[ \t\r\n]*("[Uu][Tt][Ff]-8"|'[Uu][Tt][Ff]-8'))?` +
	`([ \t\r\n]+standalone[ \t\r\n]*=[ \t\r\n]*("(yes|no)"|'(yes|no)'))?[ \t\r\n]*\?>`)

var (
	xmlName        = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
	attributeValue = regexp.MustCompile(`"[^"]*"|'[^']*'`)
	xmlSpace       = regexp.MustCompile(`^[!-z|~]*$`) // printable ASCII, no braces
	// Go reads a reference to half a surrogate pair as U+FFFD; it is not a character.
	surrogate = regexp.MustCompile(`&#(x0*[dD][89a-fA-F][0-9a-fA-F]{2}|0*(5529[6-9]|55[3-9][0-9]{2}|56[0-9]{3}|57[0-2][0-9]{2}|573[0-3][0-9]|5734[0-3]));`)
	// Go allows these in comments; XML does not allow them anywhere.
	notXML          = regexp.MustCompile(`[\x00-\x08\x0b\x0c\x0e-\x1f\x{fffe}\x{ffff}]`)
	joinedAttribute = regexp.MustCompile(`""[^ \t\r\n/>]`)
)

// checkNames refuses namespace mistakes that Go's decoder lets pass and other
// parsers do not: prefixes that are not declared, reserved ones declared again, and
// repeated attributes. Names must be ASCII, as all of ISO 20022's are.
func checkNames(raw []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	// The declared prefixes of each open element, with their namespaces.
	scopes := []map[string]string{{"": "", "xml": "http://www.w3.org/XML/1998/namespace"}}
	for {
		start := dec.InputOffset()
		token, err := dec.RawToken()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if text := raw[start:dec.InputOffset()]; surrogate.Match(text) {
			switch token.(type) {
			case xml.StartElement, xml.CharData:
				if !bytes.HasPrefix(text, []byte("<![CDATA[")) {
					return fmt.Errorf("%w: a reference to no character", ErrInvalid)
				}
			}
		}
		if _, end := token.(xml.EndElement); end && len(scopes) > 1 {
			scopes = scopes[:len(scopes)-1]
		}
		element, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if joinedAttribute.Match(attributeValue.ReplaceAll(raw[start:dec.InputOffset()], []byte(`""`))) {
			return fmt.Errorf("%w: no space between attributes", ErrInvalid)
		}
		scope := maps.Clone(scopes[len(scopes)-1])
		scopes = append(scopes, scope)
		seen := map[xml.Name]bool{}
		var names []xml.Name // attributes that are not declarations
		for _, a := range element.Attr {
			prefix := a.Name.Local
			switch {
			case a.Name == xml.Name{Local: "xmlns"}:
				prefix = ""
			case a.Name.Space != "xmlns":
				names = append(names, a.Name)
				continue
			}
			if seen[a.Name] || prefix == "xml" || prefix == "xmlns" || !xmlSpace.MatchString(a.Value) ||
				prefix != "" && (a.Value == "" || !xmlName.MatchString(prefix)) ||
				strings.HasPrefix(a.Value, "http://www.w3.org/XML/") ||
				strings.HasPrefix(a.Value, "http://www.w3.org/2000/xmlns") {
				return fmt.Errorf("%w: invalid namespace declaration", ErrInvalid)
			}
			seen[a.Name] = true
			scope[prefix] = a.Value
		}
		for i, name := range append([]xml.Name{element.Name}, names...) {
			space, bound := scope[name.Space]
			if !bound || !xmlName.MatchString(name.Local) || name.Space != "" && !xmlName.MatchString(name.Space) {
				return fmt.Errorf("%w: unexpected name %s", ErrInvalid, name.Local)
			}
			if i == 0 {
				continue
			}
			if name.Space == "" {
				space = "" // the default namespace does not apply to attributes
			}
			full := xml.Name{Space: space, Local: name.Local}
			if seen[full] {
				return fmt.Errorf("%w: repeated attribute %s", ErrInvalid, name.Local)
			}
			seen[full] = true
		}
	}
}

// checkElements requires the message's own namespace family, any version of it,
// and refuses repeated payment elements and values with nested elements.
func checkElements(raw []byte, namespace string) error {
	family := namespace[:strings.LastIndexByte(namespace, '.')+1]
	if !utf8.Valid(raw) || notXML.Match(raw) || bytes.HasPrefix(raw, []byte("\ufeff")) || bytes.Contains(raw, []byte("<!DOCTYPE")) {
		return fmt.Errorf("%w: only UTF-8 without a byte order mark or DTD is accepted", ErrInvalid)
	}
	// No processing instruction but the declaration at the start: parsers differ
	// on which ones are well formed.
	if bytes.Contains(raw[len(xmlDeclaration.Find(raw)):], []byte("<?")) {
		return fmt.Errorf("%w: malformed XML declaration or processing instruction", ErrInvalid)
	}
	if err := checkNames(raw); err != nil {
		return err
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	space, text := "", ""
	var seen []map[string]bool
	leaf := 0 // depth of the open value element, if any
	roots := 0
	for {
		start := dec.InputOffset()
		token, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			if len(seen) == 0 {
				if roots++; roots > 1 {
					return fmt.Errorf("%w: more than one document", ErrInvalid)
				}
				if !strings.HasPrefix(t.Name.Space, family) {
					return ErrMessageType
				}
				space = t.Name.Space
			} else if parent := seen[len(seen)-1]; once[t.Name.Local] {
				if parent[t.Name.Local] {
					return fmt.Errorf("%w: %s appears twice", ErrInvalid, t.Name.Local)
				}
				parent[t.Name.Local] = true
			}
			if leaf > 0 {
				return fmt.Errorf("%w: element inside a value", ErrInvalid)
			}
			if (once[t.Name.Local] || leaves[t.Name.Local]) && t.Name.Space != space {
				return fmt.Errorf("%w: %s is in another namespace", ErrInvalid, t.Name.Local)
			}
			// An amount carries exactly its currency, other values nothing.
			// Namespace declarations count too: the decoder would take the value of
			// xmlns:Ccy for the currency.
			if leaves[t.Name.Local] && len(t.Attr) > 0 && (len(t.Attr) > 1 ||
				t.Attr[0].Name != xml.Name{Local: "Ccy"} || !strings.HasSuffix(t.Name.Local, "Amt")) {
				return fmt.Errorf("%w: unexpected attribute on %s", ErrInvalid, t.Name.Local)
			}
			text = ""
			seen = append(seen, map[string]bool{})
			if leaves[t.Name.Local] {
				leaf = len(seen)
			}
		case xml.Directive:
			return fmt.Errorf("%w: a DTD is not accepted", ErrInvalid)
		case xml.CharData:
			// The raw text: an entity or CDATA section is not allowed here either.
			if len(seen) == 0 && len(bytes.Trim(raw[start:dec.InputOffset()], " \t\r\n")) > 0 {
				return fmt.Errorf("%w: text outside the document", ErrInvalid)
			}
			text += string(t)
		case xml.EndElement:
			if leaf == len(seen) {
				leaf = 0
				if strings.TrimSpace(text) != text {
					return fmt.Errorf("%w: spaces around the value of %s", ErrInvalid, t.Name.Local)
				}
				// The decoder would also read 01 or +1 as one.
				if t.Name.Local == "NbOfTxs" && (text == "" || text[0] < '1' || text[0] > '9') {
					return fmt.Errorf("%w: malformed transaction count", ErrInvalid)
				}
			}
			seen = seen[:len(seen)-1]
		}
	}
}

// ParsePacs008 accepts a pacs.008 message with exactly one transfer.
func ParsePacs008(raw []byte) (Transfer, error) {
	if err := checkElements(raw, Pacs008Namespace); err != nil {
		return Transfer{}, err
	}
	var doc pacsDocument
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return Transfer{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if doc.XMLName.Local != "Document" || doc.Body.Header.MessageID == "" {
		return Transfer{}, ErrMessageType
	}
	if doc.Body.Header.Count != 1 || len(doc.Body.Tx) != 1 {
		return Transfer{}, fmt.Errorf("%w: pacs.008 mapping expects one transaction", ErrInvalid)
	}
	tx := doc.Body.Tx[0]
	t := Transfer{
		MessageID:  doc.Body.Header.MessageID,
		EndToEndID: tx.PaymentID.EndToEndID,
		CreatedAt:  doc.Body.Header.CreatedAt,
		Amount:     Amount{Currency: tx.Amount.Currency, Value: tx.Amount.Value},
		Debtor: Party{
			Name: tx.Debtor.Name, Country: tx.Debtor.country(),
			Account: tx.DebtorAccount.IBAN, Agent: tx.DebtorAgent.BIC,
		},
		Creditor: Party{
			Name: tx.Creditor.Name, Country: tx.Creditor.country(),
			Account: tx.CreditorAcct.IBAN, Agent: tx.CreditorAgent.BIC,
		},
		Remittance: remittanceText(tx.Remittance),
	}
	if err := t.Validate(); err != nil {
		return Transfer{}, err
	}
	return t, nil
}

type painDocument struct {
	XMLName xml.Name `xml:"Document"`
	Xmlns   string   `xml:"xmlns,attr,omitempty"`
	Body    painBody `xml:"CstmrCdtTrfInitn"`
}

type painBody struct {
	Header  groupHeaderXML  `xml:"GrpHdr"`
	Payment painPaymentInfo `xml:"PmtInf"`
}

type painPaymentInfo struct {
	PaymentID  string     `xml:"PmtInfId"`
	Count      int        `xml:"NbOfTxs"`
	ControlSum string     `xml:"CtrlSum,omitempty"`
	Debtor     partyXML   `xml:"Dbtr"`
	DebtorAcct accountXML `xml:"DbtrAcct"`
	DebtorAgt  agentXML   `xml:"DbtrAgt"`
	Tx         painTx     `xml:"CdtTrfTxInf"`
}

type painTx struct {
	PaymentID struct {
		EndToEndID string `xml:"EndToEndId"`
	} `xml:"PmtId"`
	Amount struct {
		Instd amountXML `xml:"InstdAmt"`
	} `xml:"Amt"`
	Creditor      partyXML       `xml:"Cdtr"`
	CreditorAcct  accountXML     `xml:"CdtrAcct"`
	CreditorAgent agentXML       `xml:"CdtrAgt"`
	Remittance    *remittanceXML `xml:"RmtInf,omitempty"`
}

// BuildPain001 renders a pain.001 customer credit transfer initiation.
func BuildPain001(t Transfer) ([]byte, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	doc := painDocument{Xmlns: Pain001Namespace, Body: painBody{
		Header: groupHeaderXML{MessageID: t.MessageID, CreatedAt: t.CreatedAt, Count: 1, ControlSum: t.Amount.Value},
		Payment: painPaymentInfo{
			PaymentID: t.MessageID, Count: 1, ControlSum: t.Amount.Value,
			Debtor:     newPartyXML(t.Debtor.Name, t.Debtor.Country),
			DebtorAcct: accountXML{IBAN: t.Debtor.Account},
			DebtorAgt:  agentXML{BIC: t.Debtor.Agent},
			Tx: painTx{
				PaymentID: struct {
					EndToEndID string `xml:"EndToEndId"`
				}{EndToEndID: t.EndToEndID},
				Amount: struct {
					Instd amountXML `xml:"InstdAmt"`
				}{Instd: amountXML{Currency: t.Amount.Currency, Value: t.Amount.Value}},
				Creditor:      newPartyXML(t.Creditor.Name, t.Creditor.Country),
				CreditorAcct:  accountXML{IBAN: t.Creditor.Account},
				CreditorAgent: agentXML{BIC: t.Creditor.Agent},
				Remittance:    remittance(t.Remittance),
			},
		},
	}}
	return marshal(doc)
}

// ParsePain001 accepts a pain.001 message with exactly one instruction.
func ParsePain001(raw []byte) (Transfer, error) {
	if err := checkElements(raw, Pain001Namespace); err != nil {
		return Transfer{}, err
	}
	var doc painDocument
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return Transfer{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if doc.XMLName.Local != "Document" || doc.Body.Header.MessageID == "" {
		return Transfer{}, ErrMessageType
	}
	payment := doc.Body.Payment
	if doc.Body.Header.Count != 1 || payment.Count != 1 {
		return Transfer{}, fmt.Errorf("%w: pain.001 mapping expects one transaction", ErrInvalid)
	}
	t := Transfer{
		MessageID:  doc.Body.Header.MessageID,
		EndToEndID: payment.Tx.PaymentID.EndToEndID,
		CreatedAt:  doc.Body.Header.CreatedAt,
		Amount:     Amount{Currency: payment.Tx.Amount.Instd.Currency, Value: payment.Tx.Amount.Instd.Value},
		Debtor: Party{
			Name: payment.Debtor.Name, Country: payment.Debtor.country(),
			Account: payment.DebtorAcct.IBAN, Agent: payment.DebtorAgt.BIC,
		},
		Creditor: Party{
			Name: payment.Tx.Creditor.Name, Country: payment.Tx.Creditor.country(),
			Account: payment.Tx.CreditorAcct.IBAN, Agent: payment.Tx.CreditorAgent.BIC,
		},
		Remittance: remittanceText(payment.Tx.Remittance),
	}
	if payment.ControlSum != "" && payment.ControlSum != t.Amount.Value {
		return Transfer{}, fmt.Errorf("%w: control sum does not match the amount", ErrInvalid)
	}
	if err := t.Validate(); err != nil {
		return Transfer{}, err
	}
	return t, nil
}

type camtDocument struct {
	XMLName xml.Name `xml:"Document"`
	Xmlns   string   `xml:"xmlns,attr,omitempty"`
	Body    camtBody `xml:"BkToCstmrStmt"`
}

type camtBody struct {
	Header    groupHeaderXML `xml:"GrpHdr"`
	Statement camtStatement  `xml:"Stmt"`
}

type camtStatement struct {
	ID      string `xml:"Id"`
	Account struct {
		IBAN     string `xml:"Id>IBAN"`
		Currency string `xml:"Ccy"`
	} `xml:"Acct"`
	Balances []camtBalance `xml:"Bal"`
	Entries  []camtEntry   `xml:"Ntry"`
}

type camtBalance struct {
	Type struct {
		Code string `xml:"CdOrPrtry>Cd"`
	} `xml:"Tp"`
	Amount    amountXML `xml:"Amt"`
	Direction string    `xml:"CdtDbtInd"`
}

type camtEntry struct {
	Amount     amountXML        `xml:"Amt"`
	Direction  string           `xml:"CdtDbtInd"`
	Status     string           `xml:"Sts"`
	BookingDay string           `xml:"BookgDt>Dt"`
	Details    *entryDetailsXML `xml:"NtryDtls,omitempty"`
}

type entryDetailsXML struct {
	TxDetails *txDetailsXML `xml:"TxDtls"`
}

type txDetailsXML struct {
	Refs    *refsXML           `xml:"Refs,omitempty"`
	Parties *relatedPartiesXML `xml:"RltdPties,omitempty"`
}

type refsXML struct {
	EndToEndID string `xml:"EndToEndId"`
}

type relatedPartiesXML struct {
	Debtor   *partyNameXML `xml:"Dbtr,omitempty"`
	Creditor *partyNameXML `xml:"Cdtr,omitempty"`
}

type partyNameXML struct {
	Name string `xml:"Nm"`
}

// BuildCamt053 renders a camt.053 bank statement.
func BuildCamt053(s Statement) ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	stmt := camtStatement{
		ID: s.MessageID,
		Account: struct {
			IBAN     string `xml:"Id>IBAN"`
			Currency string `xml:"Ccy"`
		}{IBAN: s.Account, Currency: s.Currency},
	}
	for _, balance := range s.Balances {
		item := camtBalance{
			Amount:    amountXML{Currency: balance.Amount.Currency, Value: balance.Amount.Value},
			Direction: balance.Direction,
		}
		item.Type.Code = balance.Type
		stmt.Balances = append(stmt.Balances, item)
	}
	for _, entry := range s.Entries {
		item := camtEntry{
			Amount:     amountXML{Currency: entry.Amount.Currency, Value: entry.Amount.Value},
			Direction:  entry.Direction,
			Status:     entry.Status,
			BookingDay: entry.BookingDay,
		}
		if details := entryDetails(entry); details != nil {
			item.Details = &entryDetailsXML{TxDetails: details}
		}
		stmt.Entries = append(stmt.Entries, item)
	}
	doc := camtDocument{Xmlns: Camt053Namespace, Body: camtBody{
		Header:    groupHeaderXML{MessageID: s.MessageID, CreatedAt: s.CreatedAt, Count: len(s.Entries)},
		Statement: stmt,
	}}
	return marshal(doc)
}

// ParseCamt053 accepts a camt.053 message with exactly one statement.
func ParseCamt053(raw []byte) (Statement, error) {
	var doc camtDocument
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return Statement{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if doc.XMLName.Local != "Document" || doc.Body.Header.MessageID == "" || doc.Body.Statement.ID == "" {
		return Statement{}, ErrMessageType
	}
	s := Statement{
		MessageID: doc.Body.Header.MessageID,
		CreatedAt: doc.Body.Header.CreatedAt,
		Account:   doc.Body.Statement.Account.IBAN,
		Currency:  doc.Body.Statement.Account.Currency,
	}
	for _, balance := range doc.Body.Statement.Balances {
		s.Balances = append(s.Balances, Balance{
			Type:      balance.Type.Code,
			Amount:    Amount{Currency: balance.Amount.Currency, Value: balance.Amount.Value},
			Direction: balance.Direction,
		})
	}
	for _, entry := range doc.Body.Statement.Entries {
		parsed := Entry{
			Amount:     Amount{Currency: entry.Amount.Currency, Value: entry.Amount.Value},
			Direction:  entry.Direction,
			Status:     entry.Status,
			BookingDay: entry.BookingDay,
		}
		if details := entry.Details; details != nil && details.TxDetails != nil {
			if refs := details.TxDetails.Refs; refs != nil {
				parsed.EndToEndID = refs.EndToEndID
			}
			if parties := details.TxDetails.Parties; parties != nil {
				if parties.Debtor != nil {
					parsed.DebtorName = parties.Debtor.Name
				}
				if parties.Creditor != nil {
					parsed.Creditor = parties.Creditor.Name
				}
			}
		}
		s.Entries = append(s.Entries, parsed)
	}
	if err := s.Validate(); err != nil {
		return Statement{}, err
	}
	return s, nil
}

// remittance omits the block entirely when there is no free-text remittance,
// because an empty Ustrd is not valid ISO 20022.
func remittance(value string) *remittanceXML {
	if value == "" {
		return nil
	}
	return &remittanceXML{Unstructured: []string{value}}
}

func remittanceText(r *remittanceXML) string {
	if r == nil || len(r.Unstructured) == 0 {
		return ""
	}
	return r.Unstructured[0]
}

// entryDetails builds NtryDtls only for the optional parts that are present.
func entryDetails(entry Entry) *txDetailsXML {
	if entry.EndToEndID == "" && entry.DebtorName == "" && entry.Creditor == "" {
		return nil
	}
	details := &txDetailsXML{}
	if entry.EndToEndID != "" {
		details.Refs = &refsXML{EndToEndID: entry.EndToEndID}
	}
	if entry.DebtorName != "" || entry.Creditor != "" {
		details.Parties = &relatedPartiesXML{}
		if entry.DebtorName != "" {
			details.Parties.Debtor = &partyNameXML{Name: entry.DebtorName}
		}
		if entry.Creditor != "" {
			details.Parties.Creditor = &partyNameXML{Name: entry.Creditor}
		}
	}
	return details
}

func marshal(v any) ([]byte, error) {
	body, err := xml.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}

// CountTransactions reports how many credit transfers an ISO 20022 message
// carries. The mapper supports one per message; a batch is refused.
func CountTransactions(raw []byte) (int, error) {
	var probe struct {
		XMLName xml.Name
		Pacs    *struct {
			Count int `xml:"GrpHdr>NbOfTxs"`
		} `xml:"FIToFICstmrCdtTrf"`
		Pain *struct {
			Count int `xml:"PmtInf>NbOfTxs"`
		} `xml:"CstmrCdtTrfInitn"`
	}
	if err := xml.Unmarshal(raw, &probe); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	switch probe.XMLName.Local {
	case "Document":
		if probe.Pacs != nil {
			return probe.Pacs.Count, nil
		}
		if probe.Pain != nil {
			return probe.Pain.Count, nil
		}
	}
	return 0, ErrMessageType
}
