/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"reflect"
	"testing"
)

func TestParseAllowedTargetAWSAccountIDs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		want  []string
	}{
		{name: "empty value", value: "", want: []string{}},
		{name: "single account", value: "111122223333", want: []string{"111122223333"}},
		{
			name:  "multiple trimmed accounts",
			value: "111122223333, 444455556666,",
			want:  []string{"111122223333", "444455556666"},
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got := parseAllowedTargetAWSAccountIDs(testCase.value)
			if !reflect.DeepEqual(got, testCase.want) {
				t.Fatalf("account IDs = %#v, want %#v", got, testCase.want)
			}
		})
	}
}
