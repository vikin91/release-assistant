package web

import (
	"fmt"
	"iter"
	"slices"
	"strings"

	"release-assistant/internal/app"
	"release-assistant/internal/release"
)

type (
	retestBucket struct {
		Source release.Source
		Groups []retestGroup
	}
	retestGroup struct {
		Target                    release.Target
		Key                       string
		Label, URL, Title, Branch string
		Items                     []app.RetestItem
		BatchIDs                  []uint64
	}
)

// RetestLogNewestFirst presents the latest recorded decisions at the top of the queue log.
func (p pageModel) RetestLogNewestFirst() iter.Seq2[int, app.RetestDecision] {
	return slices.Backward(p.Snapshot.RetestLog)
}

// RetestBuckets groups retries by repository while preserving the queue order within each table.
func (p pageModel) RetestBuckets() []retestBucket {
	buckets := []retestBucket{{Source: p.Snapshot.Config.ACS()}}
	for _, tab := range p.ComponentPRTabs() {
		buckets = append(buckets, retestBucket{Source: p.ConfiguredSources[prComponent(tab)]})
	}
	other := retestBucket{Source: release.Source{Name: "other repositories"}}
	for _, item := range p.Snapshot.RetestQueue {
		bucket := &other
		for i := range buckets {
			source := buckets[i].Source
			if source.Repo != item.Target.Repo {
				continue
			}
			if bucket == &other {
				bucket = &buckets[i]
			}
			if i == 0 || source.Branch == item.Branch {
				bucket = &buckets[i]
				break
			}
		}
		key := item.Target.String()
		if item.Target.Tag != "" {
			key += ":" + item.SHA
		}
		index := slices.IndexFunc(bucket.Groups, func(group retestGroup) bool { return group.Key == key })
		if index < 0 {
			label := "Tag " + item.Target.Tag
			link := commentURL(release.Proposal{Target: item.Target, SHA: item.SHA})
			if item.Target.PR > 0 {
				label = fmt.Sprintf("PR #%d", item.Target.PR)
				link = strings.TrimSuffix(link, "#new_comment_field")
			}
			index = len(bucket.Groups)
			bucket.Groups = append(bucket.Groups, retestGroup{
				Target: item.Target, Key: key, Label: label, URL: link, Title: item.Title, Branch: item.Branch,
			})
		}
		group := &bucket.Groups[index]
		group.Items = append(group.Items, item)
		if item.Target.PR > 0 && item.Batchable && item.Blocked == "" && !item.Sending {
			group.BatchIDs = append(group.BatchIDs, item.ID)
		}
	}
	if len(other.Groups) > 0 {
		buckets = append(buckets, other)
	}
	return buckets
}
