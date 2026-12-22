package aftersales

import (
	"cmp"
	"database/sql"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const unknownTicketProduct = "__unknown__"
const ticketPageSize = 20

type ticketFilter struct {
	terms                     []string
	userID, chatID, productID string
	department                string
	transfer, resolution      string
	delivery                  string
	startMS, endMS            int64
}

func ticketFilterFromQuery(c *gin.Context) (ticketFilter, error) {
	f := ticketFilter{
		userID: c.Query("user_id"), chatID: c.Query("chat_id"), productID: c.Query("product_id"),
		department: strings.TrimSpace(c.Query("department")),
		transfer:   c.Query("transfer_status"), resolution: c.Query("resolution_status"), delivery: c.Query("delivery_status"),
	}
	query := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(query) > 256 || len(f.userID) > 128 || len(f.chatID) > 128 || len(f.productID) > 128 || utf8.RuneCountInString(f.department) > 200 {
		return f, ErrInput
	}
	f.terms = strings.Fields(strings.ToLower(query))
	if !slices.Contains([]string{"", "none", "pending", "sent", "resolved", "attention"}, f.transfer) ||
		!slices.Contains([]string{"", "open", "resolved"}, f.resolution) ||
		!slices.Contains([]string{"", "attention"}, f.delivery) {
		return f, ErrInput
	}
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return f, err
	}
	for _, item := range []struct {
		date string
		end  bool
		dst  *int64
	}{{c.Query("start_date"), false, &f.startMS}, {c.Query("end_date"), true, &f.endMS}} {
		if item.date == "" {
			continue
		}
		date, err := time.ParseInLocation("2006-01-02", item.date, zone)
		if err != nil || date.Year() < 1970 || date.Year() > 9998 {
			return f, ErrInput
		}
		if item.end {
			date = date.AddDate(0, 0, 1)
		}
		*item.dst = date.UnixMilli()
	}
	if f.startMS != 0 && f.endMS != 0 && f.startMS >= f.endMS {
		return f, ErrInput
	}
	return f, nil
}

type ticketOption struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Departments []string `json:"departments,omitempty"`
}

type ticketOptions struct {
	Senders     []ticketOption `json:"senders"`
	Departments []ticketOption `json:"departments"`
	Groups      []ticketOption `json:"groups"`
	Products    []ticketOption `json:"products"`
}

type ticketPage struct {
	Items    []ticketHead  `json:"items"`
	Total    int           `json:"total"`
	PageSize int           `json:"page_size"`
	Options  ticketOptions `json:"options"`
}

func addTicketProducts(ids []string, more ...string) []string {
	for _, id := range more {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// The catalog is used for old records without explicit product observations,
// including retired products. No product is inferred solely from the group.
func historyCatalog(products []catalog.Product) []catalog.Product {
	result := slices.Clone(products)
	for i := range result {
		result[i].Enabled = true
		result[i].Aliases = append(slices.Clone(result[i].Aliases), result[i].Code)
	}
	return result
}

var archivedCitation = regexp.MustCompile(`(?im)(?:〔|(?:^|\n)[\t ]*(?:来源|sources?)[\t :：]*\n?[\t ]*)([^·\n〔〕]{1,100})[\t ]*·`)

func citationProducts(products []catalog.Product, text string) []string {
	var ids []string
	for _, match := range archivedCitation.FindAllStringSubmatch(text, -1) {
		name := strings.TrimSpace(match[1])
		var candidates []string
		for _, p := range products {
			for _, alias := range append([]string{p.ID, p.Code, p.Name}, p.Aliases...) {
				if strings.EqualFold(name, alias) {
					candidates = addTicketProducts(candidates, p.ID)
					break
				}
			}
		}
		if len(candidates) == 1 {
			ids = addTicketProducts(ids, candidates[0])
		}
	}
	return ids
}

func inputProducts(ids []string, value archivedInput, products []catalog.Product) []string {
	ids = addTicketProducts(ids, value.ProductIDs...)
	for _, observation := range catalog.Observe(products, value.Text, "history", 0) {
		ids = addTicketProducts(ids, observation.ProductID)
	}
	return ids
}

type ticketMatch struct {
	head      *ticketHead
	terms     []bool
	citations []string
}

type ticketHit struct {
	TurnID          string `json:"turn_id"`
	Kind            string `json:"kind"`
	TaskID          string `json:"task_id,omitempty"`
	AttemptNo       int64  `json:"attempt_no,omitempty"`
	SourceMessageID string `json:"source_message_id,omitempty"`
	Excerpt         string `json:"excerpt"`
	score           int
	seq, order      int64
}

const ticketHitPreviewLimit = 3

func ticketHitRank(kind string) int {
	switch kind {
	case "question":
		return 0
	case "reply":
		return 1
	default:
		return 2
	}
}

func (m *ticketMatch) search(terms []string, text string, hit *ticketHit) {
	if len(terms) == 0 || text == "" {
		return
	}
	folded := strings.ToLower(text)
	first, length, score := -1, 0, 0
	for i, term := range terms {
		if at := strings.Index(folded, term); at >= 0 {
			m.terms[i] = true
			score++
			if first < 0 || at < first || (at == first && len(term) > length) {
				first, length = at, len(term)
			}
		}
	}
	if hit == nil || first < 0 {
		return
	}
	// Lower case mapping can change UTF-8 byte length. Trim the original
	// message by rune positions so that Chinese and emoji remain intact.
	start := utf8.RuneCountInString(folded[:first])
	end := start + utf8.RuneCountInString(folded[first:first+length])
	chars := []rune(text)
	// Keep the first match near the start of the compact, two-line preview.
	left := max(0, start-16)
	right := min(len(chars), max(left+100, end+24))
	hit.Excerpt = string(chars[left:right])
	if left > 0 {
		hit.Excerpt = "…" + hit.Excerpt
	}
	if right < len(chars) {
		hit.Excerpt += "…"
	}
	hit.score = score
	m.head.SearchHitCount++
	m.head.SearchHits = append(m.head.SearchHits, *hit)
	slices.SortStableFunc(m.head.SearchHits, func(a, b ticketHit) int {
		if order := cmp.Compare(b.score, a.score); order != 0 {
			return order
		}
		if order := cmp.Compare(a.seq, b.seq); order != 0 {
			return order
		}
		// Question, bot replies, and group replies follow the detail order.
		if order := cmp.Compare(ticketHitRank(a.Kind), ticketHitRank(b.Kind)); order != 0 {
			return order
		}
		return cmp.Compare(a.order, b.order)
	})
	if len(m.head.SearchHits) > ticketHitPreviewLimit {
		m.head.SearchHits = m.head.SearchHits[:ticketHitPreviewLimit]
	}
}

func (m *ticketMatch) matches(f ticketFilter) bool {
	h := m.head
	if f.userID != "" && f.userID != h.UserID || f.chatID != "" && f.chatID != h.ChatID ||
		f.department != "" && !slices.Contains(h.SenderDepartments, f.department) ||
		f.transfer != "" && f.transfer != h.TransferStatus || f.resolution == "resolved" && h.ResolvedMS == 0 ||
		f.delivery == "attention" && !h.DeliveryAttention ||
		f.resolution == "open" && h.ResolvedMS != 0 || f.startMS != 0 && h.CreatedMS < f.startMS ||
		f.endMS != 0 && h.CreatedMS >= f.endMS {
		return false
	}
	if f.productID == unknownTicketProduct && len(h.ProductIDs) != 0 ||
		f.productID != "" && f.productID != unknownTicketProduct && !slices.Contains(h.ProductIDs, f.productID) {
		return false
	}
	return !slices.Contains(m.terms, false)
}

func sortedTicketOptions(values map[string]string) []ticketOption {
	rows := make([]ticketOption, 0, len(values))
	for id, name := range values {
		rows = append(rows, ticketOption{ID: id, Name: name})
	}
	slices.SortFunc(rows, func(a, b ticketOption) int {
		if order := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	return rows
}

// Search decrypts only tenant/channel-scoped text records in memory. Images
// and transient runtime payloads are excluded, and no plaintext index is made.
// A single consistent snapshot is filtered before pagination.
func listTicketHistory(db *gorm.DB, tenant uint64, channel string, page int, filter ticketFilter, key []byte) (ticketPage, error) {
	var result ticketPage
	err := db.Transaction(func(tx *gorm.DB) error {
		heads, err := ticketHeads(tx, tenant, channel, "", -1, 0, key)
		if err != nil {
			return err
		}
		products, err := center.List(tx.Statement.Context, tx, tenant)
		if err != nil {
			return err
		}
		products = historyCatalog(products)
		matches := make(map[string]*ticketMatch, len(heads))
		for i := range heads {
			head := &heads[i]
			match := &ticketMatch{head: head, terms: make([]bool, len(filter.terms))}
			match.search(filter.terms, head.ID, nil)
			matches[head.ID] = match
		}
		inputs, err := ticketScope(tx, tenant, channel).Select("t.ticket_id,t.id,t.seq,t.archive_input_cipher").Order("t.seq").Rows()
		if err != nil {
			return err
		}
		for inputs.Next() {
			var id, turnID, cipher string
			var seq int64
			if err := inputs.Scan(&id, &turnID, &seq, &cipher); err != nil {
				inputs.Close()
				return err
			}
			match := matches[id]
			if match == nil {
				continue
			}
			value, err := readArchivedInput(cipher, key)
			if err != nil {
				inputs.Close()
				return err
			}
			match.head.ProductIDs = inputProducts(match.head.ProductIDs, value, products)
			if match.head.SenderName == "" && value.SenderName != "" {
				match.head.SenderName = value.SenderName
			}
			if len(match.head.SenderDepartments) == 0 && len(value.SenderDepartments) > 0 {
				match.head.SenderDepartments = value.SenderDepartments
			}
			if match.head.GroupName == "" && value.GroupName != "" {
				match.head.GroupName = value.GroupName
			}
			match.search(filter.terms, value.Text, &ticketHit{TurnID: turnID, Kind: "question", seq: seq})
			for i, message := range value.RelatedMessages {
				match.search(filter.terms, message.Text, &ticketHit{TurnID: turnID, Kind: "group_reply", SourceMessageID: message.SourceMessageID, seq: seq, order: int64(i)})
			}
		}
		if err := inputs.Err(); err != nil {
			inputs.Close()
			return err
		}
		inputs.Close()
		replies, err := ticketScope(tx, tenant, channel).
			Joins("JOIN support_delivery_tasks d ON d.turn_id=t.id JOIN support_delivery_attempts a ON a.task_id=d.id").
			Where("a.archive_reply_cipher<>''").Select("t.ticket_id,t.id,t.seq,a.task_id,a.attempt_no,a.started_ms,a.archive_reply_cipher").Order("t.seq,a.started_ms,a.task_id,a.attempt_no").Rows()
		if err != nil {
			return err
		}
		defer replies.Close()
		for replies.Next() {
			var id, turnID, taskID, cipher string
			var seq, attemptNo, startedMS int64
			if err := replies.Scan(&id, &turnID, &seq, &taskID, &attemptNo, &startedMS, &cipher); err != nil {
				return err
			}
			match := matches[id]
			if match == nil || len(filter.terms) == 0 && len(match.head.ProductIDs) > 0 {
				continue
			}
			reply, err := readArchivedReply(cipher, key)
			if err != nil {
				return err
			}
			match.search(filter.terms, reply.Text, &ticketHit{TurnID: turnID, Kind: "reply", TaskID: taskID, AttemptNo: attemptNo, seq: seq, order: startedMS})
			if len(match.head.ProductIDs) == 0 {
				match.citations = addTicketProducts(match.citations, citationProducts(products, reply.Text)...)
			}
		}
		if err := replies.Err(); err != nil {
			return err
		}
		finishTicketList(&result, heads, matches, products, page, filter)
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return result, err
}

func finishTicketList(result *ticketPage, heads []ticketHead, matches map[string]*ticketMatch, products []catalog.Product, page int, filter ticketFilter) {
	senders, groups, productNames := map[string]string{}, map[string]string{}, map[string]string{}
	departments := map[string]string{}
	senderDepartments := map[string][]string{}
	for _, p := range products {
		productNames[p.ID] = p.Name
		if productNames[p.ID] == "" {
			productNames[p.ID] = p.Code
		}
	}
	result.Items = []ticketHead{}
	result.PageSize = ticketPageSize
	offset := (page - 1) * ticketPageSize
	for i := range heads {
		h := &heads[i]
		match := matches[h.ID]
		if len(h.ProductIDs) == 0 {
			h.ProductIDs = addTicketProducts(h.ProductIDs, match.citations...)
		}
		slices.Sort(h.ProductIDs)
		if senders[h.UserID] == "" {
			senders[h.UserID] = h.SenderName
		}
		for _, department := range h.SenderDepartments {
			if department == "" {
				continue
			}
			departments[department] = department
			if !slices.Contains(senderDepartments[h.UserID], department) {
				senderDepartments[h.UserID] = append(senderDepartments[h.UserID], department)
			}
		}
		if groups[h.ChatID] == "" {
			groups[h.ChatID] = h.GroupName
		}
		for _, id := range h.ProductIDs {
			if productNames[id] == "" {
				productNames[id] = strings.ToUpper(id)
			}
		}
		if !match.matches(filter) {
			continue
		}
		if result.Total >= offset && len(result.Items) < ticketPageSize {
			result.Items = append(result.Items, *h)
		}
		result.Total++
	}
	senderOptions := sortedTicketOptions(senders)
	for i := range senderOptions {
		senderOptions[i].Departments = senderDepartments[senderOptions[i].ID]
		slices.Sort(senderOptions[i].Departments)
	}
	result.Options = ticketOptions{Senders: senderOptions, Departments: sortedTicketOptions(departments), Groups: sortedTicketOptions(groups), Products: sortedTicketOptions(productNames)}
}

func detailTicketProducts(db *gorm.DB, tenant uint64, detail *ticketDetail) error {
	products, err := center.List(db.Statement.Context, db, tenant)
	if err != nil {
		return err
	}
	products = historyCatalog(products)
	for _, turn := range detail.Turns {
		detail.ProductIDs = inputProducts(detail.ProductIDs, turn.archivedInput, products)
		if detail.SenderName == "" {
			detail.SenderName = turn.SenderName
		}
		if len(detail.SenderDepartments) == 0 && len(turn.SenderDepartments) > 0 {
			detail.SenderDepartments = turn.SenderDepartments
		}
		if detail.GroupName == "" {
			detail.GroupName = turn.GroupName
		}
	}
	if len(detail.ProductIDs) == 0 {
		for _, turn := range detail.Turns {
			for _, reply := range turn.Replies {
				detail.ProductIDs = addTicketProducts(detail.ProductIDs, citationProducts(products, reply.Text)...)
			}
		}
	}
	slices.Sort(detail.ProductIDs)
	return nil
}
