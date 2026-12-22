package center_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/application/repository"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/types"
)

const path = "/api/v1/support/products"

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	file := filepath.Join(t.TempDir(), "tmp-20261217-product-center.db")
	require.NoError(t, database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: file}))
	db, err := gorm.Open(sqlite.Open(file+"?_busy_timeout=5000&_foreign_keys=on&_txlock=immediate"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return db
}

type client struct {
	router *gin.Engine
	tenant uint64
}

func api(db *gorm.DB, tenant uint64) client {
	r := gin.New()
	center.Register(r.Group(path), db)
	return client{r, tenant}
}
func (c client) call(t *testing.T, method, suffix, body string, want int) string {
	t.Helper()
	req := httptest.NewRequest(method, path+suffix, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if c.tenant != 0 {
		req = req.WithContext(context.WithValue(req.Context(), types.TenantIDContextKey, c.tenant))
	}
	w := httptest.NewRecorder()
	c.router.ServeHTTP(w, req)
	require.Equal(t, want, w.Code, w.Body.String())
	var response struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Message string          `json:"message"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.Equal(t, want == 200, response.Success)
	if want != 200 {
		require.NotEmpty(t, response.Message)
	}
	return string(response.Data)
}

func TestProductCenterTenantAndRevision(t *testing.T) {
	db := testDB(t)
	a, b := api(db, 1), api(db, 2)
	const create = `{"code":"nsag","name":"网关","enabled":true}`
	created := a.call(t, "POST", "", create, 200)
	require.Contains(t, created, `"id":"nsag"`)
	require.Contains(t, created, `"code":"NSAG"`)
	require.Contains(t, created, `"revision":1`)
	require.JSONEq(t, created, a.call(t, "GET", "/nsag", "", 200))
	require.JSONEq(t, "[]", b.call(t, "GET", "", "", 200))
	b.call(t, "GET", "/nsag", "", 404)
	b.call(t, "POST", "", create, 200)
	a.call(t, "POST", "", create, 409)
	update := strings.Replace(created, "网关", "新名称", 1)
	saved := a.call(t, "PUT", "/nsag", update, 200)
	require.Contains(t, saved, `"revision":2`)
	a.call(t, "PUT", "/nsag", created, 409)
	require.JSONEq(t, "["+saved+"]", a.call(t, "GET", "", "", 200))
	require.JSONEq(t, created, b.call(t, "GET", "/nsag", "", 200))
	a.call(t, "POST", "", `{"tenant_id":2,"code":"other","name":"注入"}`, 400)
	api(db, 0).call(t, "GET", "", "", 401)
}

func TestProductKBValidationAndSharedUnbind(t *testing.T) {
	db := testDB(t)
	require.NoError(t, db.Exec(`INSERT INTO knowledge_bases(id,name,tenant_id,type,embedding_model_id,summary_model_id,is_temporary)
 VALUES ('shared','手册',1,'document','e','s',false),('faq','常见问题',1,'faq','e','s',false),
 ('hidden','临时',1,'document','e','s',true),('foreign','其他',2,'document','e','s',false)`).Error)
	c := api(db, 1)
	const p = `{"code":"nsag","name":"网关","resources":[{"kind":"document","ref":"shared","scope":{"all":true}},{"kind":"faq","ref":"faq","scope":{"series":["7.x"]}}]}`
	for _, id := range []string{"missing", "hidden", "foreign", "faq"} {
		c.call(t, "POST", "", strings.Replace(p, "shared", id, 1), 400)
	}
	require.JSONEq(t, "[]", c.call(t, "GET", "", "", 200))
	c.call(t, "POST", "", p, 200)
	ca := strings.NewReplacer("nsag", "ca", "网关", "证书").Replace(p)
	c.call(t, "POST", "", ca, 200)
	repo := repository.NewKnowledgeBaseRepository(db)
	ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(1))
	require.ErrorIs(t, repo.DeleteKnowledgeBase(ctx, "shared"), repository.ErrKnowledgeBaseBound)
	for _, code := range []string{"nsag", "ca"} {
		if code == "ca" {
			require.ErrorIs(t, repo.DeleteKnowledgeBase(ctx, "shared"), repository.ErrKnowledgeBaseBound)
			_, err := repo.GetKnowledgeBaseByID(ctx, "shared")
			require.NoError(t, err)
		}
		c.call(t, "PUT", "/"+code, `{"code":"`+code+`","name":"停用","resources":[],"revision":1}`, 200)
	}
	require.NoError(t, repo.DeleteKnowledgeBase(ctx, "shared"))
	_, err := repo.GetKnowledgeBaseByID(ctx, "shared")
	require.ErrorIs(t, err, repository.ErrKnowledgeBaseNotFound)
	_, err = repo.GetKnowledgeBaseByID(ctx, "faq")
	require.NoError(t, err)
	c.call(t, "POST", "", strings.Replace(p, "nsag", "new", 1), 400)
}

func TestProductVersionOwnershipAndPinnedRelease(t *testing.T) {
	db := testDB(t)
	c := api(db, 1)
	const product = `{"code":"NSAG","name":"网关","enabled":true,
 "resources":[{"kind":"repository","ref":"gateway","scope":{"all":true}}],
 "versions":[{"version":"7.0.28","series":"7.x","status":"active","released_at":"2026-12-10","evidence_ref":"release-28",
 "modules":[{"module_id":"admin","repository_ref":"gateway","ref":"v7.0.28","commit_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}]}`
	created := c.call(t, "POST", "", product, 200)
	c.call(t, "PUT", "/nsag", strings.ReplaceAll(created, strings.Repeat("a", 40), strings.Repeat("b", 40)), 400)
	c.call(t, "PUT", "/nsag", strings.Replace(created, `"status":"active"`, `"status":"draft"`, 1), 400)
	c.call(t, "PUT", "/nsag", strings.Replace(created, `"version":"7.0.28"`, `"version":"7.0.31"`, 1), 400)
	c.call(t, "PUT", "/nsag", `{"code":"NSAG","name":"网关","revision":1}`, 400)
	c.call(t, "PUT", "/nsag", strings.Replace(created, `"code":"NSAG"`, `"code":"AISG"`, 1), 400)
	// A published child ID belongs to its original product and tenant.
	copied := strings.NewReplacer(`"id":"nsag"`, `"id":"aisg"`, `"code":"NSAG"`, `"code":"AISG"`, `"revision":1`, `"revision":0`).Replace(created)
	c.call(t, "POST", "", copied, 400)
	c.call(t, "POST", "", strings.Replace(product, "NSAG", "AISG", 1), 200)
	retired := strings.Replace(created, `"status":"active"`, `"status":"retired"`, 1)
	c.call(t, "PUT", "/nsag", retired, 200)
	items, err := center.List(context.Background(), db, 1)
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, "retired", items[1].Versions[0].Status)
	require.NotEqual(t, items[0].Versions[0].ID, items[1].Versions[0].ID)
}

func TestCompatibilityRequiresLocalCounterpart(t *testing.T) {
	db := testDB(t)
	a, b := api(db, 1), api(db, 2)
	const ca = `{"code":"CA","name":"证书","enabled":true}`
	const gateway = `{"code":"NSAG","name":"网关","compatibilities":[{"related_product_id":"ca","usage":"client_certificate_login","scope":{"series":["7.x"]},"related_scope":{"series":["5.x"]},"result":"supported","status":"published","verified_at":"2026-11-01","evidence_ref":"report-1"}]}`
	b.call(t, "POST", "", ca, 200)
	a.call(t, "POST", "", gateway, 400)
	a.call(t, "POST", "", ca, 200)
	created := a.call(t, "POST", "", gateway, 200)
	a.call(t, "PUT", "/nsag", `{"code":"nsag","name":"网关","revision":1}`, 400)
	withdrawn := strings.Replace(created, "published", "withdrawn", 1)
	a.call(t, "PUT", "/nsag", withdrawn, 200)
}

func TestManualReleaseWithDocumentedStatusAndUnknownDate(t *testing.T) {
	db := testDB(t)
	c := api(db, 1)
	const body = `{"code":"NSAG","name":"网关","enabled":true,"versions":[{"version":"7.0.30.1","series":"7.0.x","status":"active","evidence_ref":"git:version-support-baseline:7.0.30.1","changes":"已发布抗量子版，默认不推荐升级"},{"version":"7.0.30.0","series":"7.0.x","status":"draft","evidence_ref":"git:version-support-baseline:7.0.30.0"}]}`
	created := c.call(t, "POST", "", body, 200)
	require.Contains(t, created, `"released_at":""`)
	require.Contains(t, created, `"modules":[]`)
	updated := c.call(t, "PUT", "/nsag", strings.Replace(created, "默认不推荐升级", "现场已安装时按实际版本支持", 1), 200)
	require.Contains(t, updated, "现场已安装时按实际版本支持")
	c.call(t, "PUT", "/nsag", strings.Replace(updated, `"evidence_ref":"git:version-support-baseline:7.0.30.1"`, `"evidence_ref":""`, 1), 400)
}

func TestOnlySyncCanEstablishUndatedIndexRelease(t *testing.T) {
	db := testDB(t)
	c := api(db, 1)
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, uint64(1))
	const product = `{"code":"NSAG","name":"网关","versions":[{"version":"7.0.29.2","series":"7.0.x","status":"active","evidence_ref":"git:release-component-index:7.0.29.2"}]}`
	c.call(t, "POST", "", product, 400)
	c.call(t, "POST", "", strings.Replace(product, "active", "retired", 1), 400)

	// Even a genuine indexed draft is not proof of a release.
	var p catalog.Product
	require.NoError(t, json.Unmarshal([]byte(product), &p))
	p.Versions[0].Status = "draft"
	require.NoError(t, center.Create(ctx, db, &p))
	draft := c.call(t, "GET", "/nsag", "", 200)
	c.call(t, "PUT", "/nsag", strings.Replace(draft, "draft", "active", 1), 400)
	c.call(t, "PUT", "/nsag", strings.Replace(draft, "draft", "retired", 1), 400)

	p.Versions[0].Status = "active"
	require.NoError(t, center.Update(ctx, db, &p))
	synced := c.call(t, "GET", "/nsag", "", 200)
	edited := c.call(t, "PUT", "/nsag", strings.Replace(synced, "网关", "新名称", 1), 200)
	retired := c.call(t, "PUT", "/nsag", strings.Replace(edited, "active", "retired", 1), 200)
	dated := c.call(t, "PUT", "/nsag", strings.Replace(retired, `"released_at":""`, `"released_at":"2026-11-12"`, 1), 200)
	c.call(t, "PUT", "/nsag", strings.Replace(dated, "2026-11-12", "", 1), 400)
	require.JSONEq(t, dated, c.call(t, "GET", "/nsag", "", 200))
}

func TestRebindingKBDoesNotRestoreApprovals(t *testing.T) {
	db := testDB(t)
	require.NoError(t, db.Exec(`INSERT INTO knowledge_bases(id,name,tenant_id,type,embedding_model_id,summary_model_id)
 VALUES ('shared','手册',1,'document','e','s')`).Error)
	c := api(db, 1)
	publication.Register(c.router.Group(path), db)
	const product = `{"code":"nsag","name":"网关","enabled":true,"resources":[{"kind":"document","ref":"shared","scope":{"all":true}},{"kind":"document","purpose":"identify","ref":"shared","scope":{"all":true}}]}`
	created := c.call(t, "POST", "", product, 200)
	const review = "/nsag/review"
	sheet := func(purpose string) map[string]any {
		var out map[string]any
		require.NoError(t, json.Unmarshal([]byte(c.call(t, "POST", review, `{"kb_id":"shared","purpose":"`+purpose+`"}`, 200)), &out))
		return out
	}
	for _, purpose := range []string{"answer", "identify"} {
		row := sheet(purpose)
		row["kb_id"], row["purpose"] = "shared", purpose
		body, err := json.Marshal(row)
		require.NoError(t, err)
		c.call(t, "PUT", review, string(body), 200)
	}
	c.call(t, "PUT", "/nsag", `{"code":"nsag","name":"网关","enabled":true,"revision":1,"resources":[{"kind":"document","ref":"shared","scope":{"all":true}}]}`, 200)
	c.call(t, "PUT", "/nsag", strings.Replace(created, `"revision":1`, `"revision":2`, 1), 200)
	require.EqualValues(t, 1, sheet("answer")["revision"])
	require.EqualValues(t, 0, sheet("identify")["revision"])
}

func TestConcurrentEditorsCannotOverwriteOneAnother(t *testing.T) {
	db := testDB(t)
	c := api(db, 1)
	original := c.call(t, "POST", "", `{"code":"NSAG","name":"网关","enabled":true}`, 200)
	broken := strings.Replace(original, `"resources":[]`, `"resources":[{"kind":"document","ref":"no-such-kb","scope":{"all":true}}]`, 1)
	c.call(t, "PUT", "/nsag", broken, 400)
	require.JSONEq(t, original, c.call(t, "GET", "/nsag", "", 200), "a failed edit must not consume a revision")

	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, name := range []string{"编辑一", "编辑二"} {
		req := httptest.NewRequest("PUT", path+"/nsag", strings.NewReader(strings.Replace(original, "网关", name, 1)))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.WithValue(req.Context(), types.TenantIDContextKey, uint64(1)))
		go func() {
			<-start
			w := httptest.NewRecorder()
			c.router.ServeHTTP(w, req)
			results <- w
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.Code != 200 {
		first, second = second, first
	}
	require.Equal(t, 200, first.Code, first.Body.String())
	require.Equal(t, 409, second.Code, second.Body.String())
	var winner struct{ Data json.RawMessage }
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &winner))
	require.JSONEq(t, string(winner.Data), c.call(t, "GET", "/nsag", "", 200))
}

func TestAddingBindingAndDeletingKBCannotBothSucceed(t *testing.T) {
	db := testDB(t)
	require.NoError(t, db.Exec(`INSERT INTO knowledge_bases(id,name,tenant_id,type,embedding_model_id,summary_model_id)
 VALUES ('kb','手册',1,'document','e','s')`).Error)
	c := api(db, 1)
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, uint64(1))
	repo := repository.NewKnowledgeBaseRepository(db)
	start := make(chan struct{})
	deletion := make(chan error, 1)
	go func() { <-start; deletion <- repo.DeleteKnowledgeBase(ctx, "kb") }()
	body := `{"code":"NSAG","name":"网关","resources":[{"kind":"document","ref":"kb","scope":{"all":true}}]}`
	req := httptest.NewRequest("POST", path, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	close(start)
	c.router.ServeHTTP(w, req)
	err := <-deletion
	if w.Code == 200 {
		require.ErrorIs(t, err, repository.ErrKnowledgeBaseBound)
		_, err = repo.GetKnowledgeBaseByID(ctx, "kb")
		require.NoError(t, err)
	} else {
		require.Equal(t, 400, w.Code)
		require.NoError(t, err)
		require.JSONEq(t, "[]", c.call(t, "GET", "", "", 200))
	}
}
