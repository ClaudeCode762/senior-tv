package main

import (
	"log"
	"sync"
	"time"
)

// EventLog keeps the last events in memory for the status page (understandable wording).
type EventLog struct {
	mu    sync.Mutex
	items []LogItem
}

type LogItem struct {
	Time time.Time `json:"time"`
	Text string    `json:"text"`
}

func (l *EventLog) Add(text string) {
	log.Print(text)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items = append(l.items, LogItem{time.Now(), text})
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	for len(l.items) > 0 && (len(l.items) > 300 || l.items[0].Time.Before(cutoff)) {
		l.items = l.items[1:]
	}
}

func (l *EventLog) List() []LogItem {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LogItem, len(l.items))
	for i := range l.items {
		out[len(l.items)-1-i] = l.items[i]
	}
	return out
}
