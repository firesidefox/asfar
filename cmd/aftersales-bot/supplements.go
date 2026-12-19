package main

import (
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/clientkb"
	"github.com/Tencent/WeKnora/internal/aftersales/clientsource"
	"github.com/Tencent/WeKnora/internal/aftersales/issueindex"
	"github.com/Tencent/WeKnora/internal/aftersales/screenocr"
)

// Pin these private snapshots for the lifetime of the channel. A refresh
// changes the revision, so queued turns cannot reuse another set of sources.
func (o options) supplements() (aftersales.Config, func(), error) {
	c := aftersales.Config{Snapshot: "p2"}
	closeSources := func() {}
	if o.publishedLinks != "" {
		links, err := aftersales.LoadPublishedLinks(o.publishedLinks)
		if err != nil {
			return c, nil, fmt.Errorf("无法加载已核准的资料入口清单（%w）", err)
		}
		c.ReplyLinks = links
	}
	if o.publishedImages != "" {
		images, revision, err := loadPublishedImages(o.publishedImages, time.Now())
		if err != nil {
			return c, nil, fmt.Errorf("无法加载已核准的回复配图清单（%w）", err)
		}
		c.ReplyImages = images
		if revision != "" {
			c.Snapshot += "/images/" + revision
		}
	}
	if o.imageOCR != "" {
		read, err := screenocr.New(o.imageOCR)
		if err != nil {
			return c, nil, err
		}
		c.ImageOCR = read
		c.Snapshot += fmt.Sprintf("/ocr/%x", sha256.Sum256([]byte(o.imageOCR)))
	}
	if o.issueIndex != "" {
		index, err := issueindex.Open(o.issueIndex)
		if err != nil {
			return c, nil, err
		}
		c.ReadIssues = index.Read
		c.Snapshot += "/issues/" + index.Revision()
		if o.kws != "" {
			if o.issueEvidence {
				c.ReadIssues, err = index.WithEvidenceKWS(o.kws)
				c.Snapshot += "/explicit-evidence"
			} else {
				c.ReadIssues, err = index.WithKWS(o.kws)
			}
			if err != nil {
				return c, nil, err
			}
			c.Snapshot += fmt.Sprintf("/kws/%x", sha256.Sum256([]byte(o.kws)))
		}
	}
	if o.gatewayRoot != "" {
		reader, err := clientsource.NewGateway(o.gatewayRoot)
		if err != nil {
			return c, nil, err
		}
		c.ModuleSource = reader.Lookup
		c.ModuleCoverage = reader.Coverage
		c.Snapshot += "/module-source/" + reader.Revision()
	}
	if o.clientSourceRoot != "" {
		reader, err := clientsource.New(o.clientSourceRoot)
		if err != nil {
			return c, nil, err
		}
		c.ClientSource = reader.Lookup
		c.ClientCoverage = reader.Coverage
		c.Snapshot += "/client-source/" + reader.Revision()
	}
	if o.clientKB != "" {
		kb, err := clientkb.Open(o.clientKB)
		if err != nil {
			return c, nil, err
		}
		c.ClientKnowledge = kb
		closeSources = func() { _ = kb.Close() }
		c.Snapshot += "/client/" + kb.Revision()
	}
	return c, closeSources, nil
}
