package aftersales

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RegisterTickets is mounted on the existing tenant-admin support group.
func RegisterTickets(group *gin.RouterGroup, db *gorm.DB, key []byte) {
	group.GET("/tickets", func(c *gin.Context) {
		tenant, channel, ok := ticketRequest(c)
		if !ok {
			return
		}
		page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
		if err != nil || page < 1 || page > 1000000 {
			ticketResult(c, nil, ErrInput)
			return
		}
		filter, err := ticketFilterFromQuery(c)
		if err != nil {
			ticketResult(c, nil, err)
			return
		}
		result, err := listTicketHistory(db.WithContext(c.Request.Context()), tenant, channel, page, filter, key)
		ticketResult(c, result, err)
	})
	group.GET("/tickets/:id", func(c *gin.Context) {
		tenant, channel, ok := ticketRequest(c)
		if !ok {
			return
		}
		data, err := ticketDetails(db.WithContext(c.Request.Context()), tenant, channel, c.Param("id"), key)
		ticketResult(c, data, err)
	})
	group.GET("/tickets/:id/turns/:turn/images/:number", func(c *gin.Context) {
		tenant, channel, ok := ticketRequest(c)
		if !ok {
			return
		}
		number, err := strconv.Atoi(c.Param("number"))
		if err != nil || number < 1 || number > 4 {
			ticketResult(c, nil, ErrInput)
			return
		}
		var row ticketImage
		err = ticketScope(db.WithContext(c.Request.Context()), tenant, channel).
			Joins("JOIN support_ticket_images i ON i.turn_id=t.id").
			Where("t.ticket_id=? AND t.id=? AND i.number=?", c.Param("id"), c.Param("turn"), number).
			Select("i.*").Take(&row).Error
		if err != nil {
			ticketResult(c, nil, err)
			return
		}
		data, err := decryptArchive(row.DataCipher, key)
		if err != nil {
			ticketResult(c, nil, err)
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, http.DetectContentType([]byte(data)), []byte(data))
	})
	group.GET("/tickets/:id/turns/:turn/replies/:task/:attempt/images/:number", func(c *gin.Context) {
		tenant, channel, ok := ticketRequest(c)
		if !ok {
			return
		}
		attempt, attemptErr := strconv.ParseInt(c.Param("attempt"), 10, 64)
		number, numberErr := strconv.Atoi(c.Param("number"))
		if attemptErr != nil || attempt < 1 || numberErr != nil || number < 1 || number > 4 {
			ticketResult(c, nil, ErrInput)
			return
		}
		var row ticketReplyImage
		err := ticketScope(db.WithContext(c.Request.Context()), tenant, channel).
			Joins("JOIN support_delivery_tasks d ON d.turn_id=t.id JOIN support_delivery_attempts a ON a.task_id=d.id").
			Joins("JOIN support_ticket_reply_images i ON i.task_id=a.task_id AND i.attempt_no=a.attempt_no").
			Where("t.ticket_id=? AND t.id=? AND a.task_id=? AND a.attempt_no=? AND i.number=? AND a.handed_ms>0", c.Param("id"), c.Param("turn"), c.Param("task"), attempt, number).
			Select("i.*").Take(&row).Error
		if err != nil {
			ticketResult(c, nil, err)
			return
		}
		data, err := decryptArchive(row.DataCipher, key)
		if err != nil {
			ticketResult(c, nil, err)
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "image/png", []byte(data))
	})
	group.POST("/tickets/:id/resolution", func(c *gin.Context) {
		tenant, channel, ok := ticketRequest(c)
		if !ok {
			return
		}
		actor, _ := types.UserIDFromContext(c.Request.Context())
		var body struct {
			Resolved *bool `json:"resolved"`
		}
		if actor == "" || c.ShouldBindJSON(&body) != nil || body.Resolved == nil {
			ticketResult(c, nil, ErrInput)
			return
		}
		id := c.Param("id")
		conn := db.WithContext(c.Request.Context())
		err := conn.Transaction(func(tx *gorm.DB) error {
			var head turn
			if err := ticketScope(tx, tenant, channel).Where("t.ticket_id=?", id).Select("t.id,t.status").Order("t.seq").Take(&head).Error; err != nil {
				return err
			}
			if head.Status == "queued" || head.Status == "running" {
				return ErrStale
			}
			resolvedAt := int64(0)
			if *body.Resolved {
				resolvedAt = time.Now().UnixMilli()
			}
			return tx.Table("support_ticket_resolutions").Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "channel_id"}, {Name: "ticket_id"}},
				DoUpdates: clause.AssignmentColumns([]string{"resolved_ms", "actor"}),
			}).Create(map[string]any{"tenant_id": tenant, "channel_id": channel, "ticket_id": id, "resolved_ms": resolvedAt, "actor": actor}).Error
		})
		ticketResult(c, gin.H{"id": id, "resolved": *body.Resolved}, err)
	})
}

func ticketRequest(c *gin.Context) (uint64, string, bool) {
	c.Header("Cache-Control", "no-store")
	tenant, _ := types.TenantIDFromContext(c.Request.Context())
	channel := c.Query("channel_id")
	if tenant == 0 || channel == "" {
		ticketResult(c, nil, ErrInput)
		return 0, "", false
	}
	return tenant, channel, true
}

func ticketResult(c *gin.Context, data any, err error) {
	if err == nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
		return
	}
	status, msg := http.StatusInternalServerError, "售后工单暂不可用，请检查历史记录密钥及存储"
	switch {
	case errors.Is(err, ErrInput):
		status, msg = http.StatusBadRequest, "请核对工单及请求参数"
	case errors.Is(err, gorm.ErrRecordNotFound):
		status, msg = http.StatusNotFound, "找不到指定工单或截图"
	case errors.Is(err, ErrStale):
		status, msg = http.StatusConflict, "工单仍在归属处理中，请稍后刷新"
	}
	c.JSON(status, gin.H{"success": false, "message": msg})
}

func ticketScope(db *gorm.DB, tenant uint64, channel string) *gorm.DB {
	return db.Table("support_turns t").
		Joins("JOIN im_channels c ON c.id=t.channel_id AND c.tenant_id=t.tenant_id AND c.scenario='after_sales' AND c.platform=t.platform AND c.deleted_at IS NULL").
		Where("t.tenant_id=? AND t.channel_id=? AND t.kind='question' AND t.ticket_id<>'' AND t.status<>'ignored'", tenant, channel)
}

type ticketHead struct {
	ID                string      `json:"id"`
	UserID            string      `json:"user_id"`
	ChatID            string      `json:"chat_id"`
	SenderName        string      `json:"sender_name"`
	SenderDepartments []string    `json:"sender_departments,omitempty" gorm:"-"`
	GroupName         string      `json:"group_name"`
	Question          string      `json:"question"`
	Available         bool        `json:"available"`
	CreatedMS         int64       `json:"created_ms"`
	UpdatedMS         int64       `json:"updated_ms"`
	TurnCount         int         `json:"turn_count"`
	TransferCount     int         `json:"transfer_count"`
	TransferStatus    string      `json:"transfer_status"`
	DeliveryAttention bool        `json:"delivery_attention"`
	ProductIDs        []string    `json:"product_ids" gorm:"-"`
	SearchHits        []ticketHit `json:"search_hits,omitempty" gorm:"-"`
	SearchHitCount    int         `json:"search_hit_count,omitempty" gorm:"-"`
	ResolvedMS        int64       `json:"resolved_ms"`
	ResolvedBy        string      `json:"resolved_by"`
	InputCipher       string      `json:"-"`
	HasResolution     bool        `json:"-"`
}

type ticketTransfer struct {
	TicketID   string   `json:"-"`
	ID         string   `json:"id"`
	TurnID     string   `json:"turn_id"`
	ProductID  string   `json:"product_id"`
	Status     string   `json:"status"`
	Reason     string   `json:"reason"`
	ResolvedMS int64    `json:"resolved_ms"`
	StaffIDs   []string `json:"staff_ids" gorm:"-"`
	StaffJSON  string   `json:"-"`
	CreatedMS  int64    `json:"created_ms"`
	AttemptNo  int64    `json:"attempt_no"`
}

func ticketTransfers(db *gorm.DB, tenant uint64, channel, id string) ([]ticketTransfer, error) {
	rows := []ticketTransfer{}
	q := ticketScope(db, tenant, channel).Joins("JOIN support_delivery_tasks d ON d.turn_id=t.id AND d.kind='escalation'")
	if id != "" {
		q = q.Where("t.ticket_id=?", id)
	}
	err := q.Select("t.ticket_id,d.id,d.turn_id,d.target AS product_id,d.status,d.reason,d.resolved_ms,d.staff_json,d.attempt_no,t.created_ms").
		Order("t.seq,d.target").Scan(&rows).Error
	for i := range rows {
		if rows[i].StaffJSON != "" {
			if e := json.Unmarshal([]byte(rows[i].StaffJSON), &rows[i].StaffIDs); e != nil {
				return nil, e
			}
		}
	}
	return rows, err
}

func (h *ticketHead) summarizeTransfers(transfers []ticketTransfer) {
	h.TransferStatus = "none"
	resolved, sent, problematic := 0, 0, false
	var lastResolved int64
	for _, transfer := range transfers {
		if transfer.Status == "cancelled" || transfer.Status == "reopened" {
			continue
		}
		h.TransferCount++
		switch transfer.Status {
		case "sent":
			sent++
			if transfer.ResolvedMS > 0 {
				resolved++
				lastResolved = max(lastResolved, transfer.ResolvedMS)
			}
		case "failed", "blocked", "unknown":
			problematic = true
		}
	}
	switch {
	case h.TransferCount == 0:
	case resolved == h.TransferCount:
		h.TransferStatus = "resolved"
		if !h.HasResolution {
			h.ResolvedMS = lastResolved
		}
	case problematic:
		h.TransferStatus = "attention"
	case sent == h.TransferCount:
		h.TransferStatus = "sent"
	default:
		h.TransferStatus = "pending"
	}
}

func ticketHeads(db *gorm.DB, tenant uint64, channel, id string, limit, offset int, key []byte) ([]ticketHead, error) {
	q := ticketScope(db, tenant, channel)
	if id != "" {
		q = q.Where("t.ticket_id=?", id)
	}
	grouped := q.Select(`t.ticket_id AS id,MIN(t.seq) AS first_seq,MIN(t.created_ms) AS created_ms,MAX(t.created_ms) AS updated_ms,COUNT(*) AS turn_count,
 MAX(CASE WHEN EXISTS (SELECT 1 FROM support_delivery_tasks d WHERE d.turn_id=t.id AND d.kind IN ('reply','escalation') AND d.status IN ('blocked','failed','unknown')) THEN 1 ELSE 0 END) AS delivery_attention`).
		Group("t.ticket_id").Order("MAX(t.created_ms) DESC,t.ticket_id").Limit(limit).Offset(offset)
	rows := []ticketHead{}
	err := db.Table("(?) h", grouped).
		Joins("JOIN support_turns t ON t.ticket_id=h.id AND t.seq=h.first_seq AND t.tenant_id=? AND t.channel_id=?", tenant, channel).
		Joins("JOIN support_session_state s ON s.id=t.state_id AND s.tenant_id=t.tenant_id AND s.channel_id=t.channel_id").
		Joins("LEFT JOIN support_ticket_resolutions r ON r.ticket_id=h.id AND r.tenant_id=t.tenant_id AND r.channel_id=t.channel_id").
		Select(`h.id,h.created_ms,h.updated_ms,h.turn_count,h.delivery_attention,s.user_id,t.chat_id,t.archive_input_cipher AS input_cipher,
 COALESCE(r.resolved_ms,0) AS resolved_ms,COALESCE(r.actor,'') AS resolved_by,(r.ticket_id IS NOT NULL) AS has_resolution`).
		Order("h.updated_ms DESC,h.id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	transfers, err := ticketTransfers(db, tenant, channel, id)
	if err != nil {
		return nil, err
	}
	byTicket := make(map[string][]ticketTransfer)
	for _, transfer := range transfers {
		byTicket[transfer.TicketID] = append(byTicket[transfer.TicketID], transfer)
	}
	for i := range rows {
		h := &rows[i]
		value, err := readArchivedInput(h.InputCipher, key)
		if err != nil {
			return nil, err
		}
		h.SenderName, h.GroupName, h.Question, h.Available = value.SenderName, value.GroupName, value.Text, h.InputCipher != ""
		h.SenderDepartments = value.SenderDepartments
		h.ProductIDs = []string{}
		for _, transfer := range byTicket[h.ID] {
			h.ProductIDs = addTicketProducts(h.ProductIDs, transfer.ProductID)
		}
		h.summarizeTransfers(byTicket[h.ID])
	}
	return rows, nil
}

func readArchivedInput(cipher string, key []byte) (archivedInput, error) {
	var value archivedInput
	data, err := decryptArchive(cipher, key)
	if err != nil || data == "" {
		return value, err
	}
	err = json.Unmarshal([]byte(data), &value)
	return value, err
}

type ticketTurn struct {
	ID          string `json:"id"`
	CreatedMS   int64  `json:"created_ms"`
	Status      string `json:"status"`
	FailureCode string `json:"failure_code"`
	InputCipher string `json:"-"`
	archivedInput
	Available bool          `json:"available"`
	Images    []int         `json:"images" gorm:"-"`
	Replies   []ticketReply `json:"replies" gorm:"-"`
}

type ticketReply struct {
	TaskID     string `json:"task_id"`
	Kind       string `json:"kind"`
	AttemptNo  int64  `json:"attempt_no"`
	Status     string `json:"status"`
	LateStatus string `json:"late_status"`
	HandedMS   int64  `json:"handed_ms"`
	FinishedMS int64  `json:"finished_ms"`
	Cipher     string `json:"-"`
	archivedReply
	Available bool  `json:"available"`
	Images    []int `json:"images" gorm:"-"`
}

type ticketDetail struct {
	ticketHead
	Turns      []ticketTurn     `json:"turns"`
	Transfers  []ticketTransfer `json:"transfers"`
	Deliveries []deliveryRow    `json:"deliveries"`
}

func ticketDetails(db *gorm.DB, tenant uint64, channel, id string, key []byte) (ticketDetail, error) {
	var detail ticketDetail
	heads, err := ticketHeads(db, tenant, channel, id, 1, 0, key)
	if err != nil {
		return detail, err
	}
	if len(heads) != 1 {
		return detail, gorm.ErrRecordNotFound
	}
	detail.ticketHead = heads[0]
	err = ticketScope(db, tenant, channel).Where("t.ticket_id=?", id).
		Select("t.id,t.created_ms,t.status,t.failure_code,t.archive_input_cipher AS input_cipher").Order("t.seq").Scan(&detail.Turns).Error
	if err != nil {
		return detail, err
	}
	// Read only the image numbers in the detail response. The encrypted image
	// data is retrieved individually through the tenant-scoped image endpoint.
	var images []ticketReplyImage
	err = ticketScope(db, tenant, channel).
		Joins("JOIN support_delivery_tasks d ON d.turn_id=t.id JOIN support_delivery_attempts a ON a.task_id=d.id").
		Joins("JOIN support_ticket_reply_images i ON i.task_id=a.task_id AND i.attempt_no=a.attempt_no").
		Where("t.ticket_id=? AND a.handed_ms>0", id).
		Select("i.task_id,i.attempt_no,i.number").Order("i.number").Scan(&images).Error
	if err != nil {
		return detail, err
	}
	type attemptKey struct {
		taskID string
		number int64
	}
	byAttempt := make(map[attemptKey][]int)
	for _, image := range images {
		key := attemptKey{image.TaskID, image.AttemptNo}
		byAttempt[key] = append(byAttempt[key], image.Number)
	}
	for i := range detail.Turns {
		t := &detail.Turns[i]
		t.archivedInput, err = readArchivedInput(t.InputCipher, key)
		if err != nil {
			return detail, err
		}
		t.Available = t.InputCipher != ""
		t.Images, t.Replies = []int{}, []ticketReply{}
		if err := db.Model(&ticketImage{}).Where("turn_id=?", t.ID).Order("number").Pluck("number", &t.Images).Error; err != nil {
			return detail, err
		}
		if err := db.Table("support_delivery_attempts a").Joins("JOIN support_delivery_tasks d ON d.id=a.task_id").Where("d.turn_id=?", t.ID).
			Select("a.task_id,d.kind,a.attempt_no,a.status,a.late_status,a.handed_ms,a.finished_ms,a.archive_reply_cipher AS cipher").
			Order("a.started_ms,a.task_id,a.attempt_no").Scan(&t.Replies).Error; err != nil {
			return detail, err
		}
		for j := range t.Replies {
			r := &t.Replies[j]
			r.Available = r.Cipher != ""
			r.Images = append([]int{}, byAttempt[attemptKey{r.TaskID, r.AttemptNo}]...)
			r.archivedReply, err = readArchivedReply(r.Cipher, key)
			if err != nil {
				return detail, err
			}
		}
	}
	detail.Transfers, err = ticketTransfers(db, tenant, channel, id)
	if err != nil {
		return detail, err
	}
	detail.Deliveries, err = deliveryRows(db, tenant, channel, "", id)
	if err != nil {
		return detail, err
	}
	return detail, detailTicketProducts(db, tenant, &detail)
}
