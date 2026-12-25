// Package sectionorder plans custom section moves without changing built-ins.
package sectionorder

import (
	"errors"

	"github.com/kvkenyon/slack-rex/internal/store"
)

type Move struct {
	Section  store.Section
	BeforeID string
}

// Plan keeps the longest subsequence in its original order to minimize writes.
// Built-ins and the final destination must remain in that subsequence.
func Plan(before, ordered []store.Section) ([]Move, error) {
	n := len(before)
	if n == 0 || len(ordered) != n {
		return nil, errors.New("provide the complete section order")
	}
	positions := make(map[string]int, n)
	for i, s := range before {
		positions[s.ID] = i
	}
	indices := make([]int, n)
	length, prev := make([]int, n), make([]int, n)
	anchor := -1
	for i, s := range ordered {
		pos, ok := positions[s.ID]
		if !ok || s.ID == "" {
			return nil, errors.New("unknown or duplicate section ID")
		}
		delete(positions, s.ID)
		indices[i] = pos
		prev[i] = -1
		if anchor < 0 {
			length[i] = 1
		}
		for j := max(anchor, 0); j < i; j++ {
			if indices[j] < pos && length[j] > 0 && length[j]+1 > length[i] {
				length[i], prev[i] = length[j]+1, j
			}
		}
		if before[pos].Type != "standard" || i == n-1 {
			if length[i] == 0 {
				return nil, errors.New("order requires moving a built-in section or an unsupported move to the end")
			}
			anchor = i
		}
	}
	fixed := n - 1
	var moves []Move
	for i := n - 1; i >= 0; i-- {
		if i == fixed {
			fixed = prev[i]
			continue
		}
		moves = append(moves, Move{Section: before[indices[i]], BeforeID: ordered[i+1].ID})
	}
	return moves, nil
}
