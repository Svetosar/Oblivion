// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !unix

package filelock

import "context"

func RLock(_ context.Context, _ string) (func(), error) { return func() {}, nil }
func Lock(_ context.Context, _ string) (func(), error)  { return func() {}, nil }
