// Copyright 2026 LiveKit, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package provider

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// matchingSets counts how many registered sets satisfy the filters, which is
// how many calls it takes to rotate through all of them.
func matchingSets(codecFilter, orientationFilter string) int {
	n := 0
	for _, specs := range videoSpecs {
		if codecFilter != "" && specs[0].codec != codecFilter {
			continue
		}
		if orientationFilter != "" && specs[0].orientation() != orientationFilter {
			continue
		}
		n++
	}
	return n
}

func TestRandomVideoSpecsHonorsTheFilters(t *testing.T) {
	cases := []struct {
		name        string
		codec       string
		orientation string
	}{
		{name: "unfiltered"},
		{name: "portrait", orientation: OrientationPortrait},
		{name: "landscape", orientation: OrientationLandscape},
		{name: "h264", codec: h264Codec},
		{name: "vp8", codec: vp8Codec},
		{name: "h264 portrait", codec: h264Codec, orientation: OrientationPortrait},
		{name: "h264 landscape", codec: h264Codec, orientation: OrientationLandscape},
		{name: "vp8 landscape", codec: vp8Codec, orientation: OrientationLandscape},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// Each call returns the next matching set, so going round once
			// checks every set the filters admit, not just whichever one the
			// rotating index happened to be pointing at.
			n := matchingSets(c.codec, c.orientation)
			require.NotZero(t, n, "no built-in video matches, the case tests nothing")

			for range n {
				specs, err := randomVideoSpecs(c.codec, c.orientation)
				require.NoError(t, err)
				require.NotEmpty(t, specs)

				for _, spec := range specs {
					if c.codec != "" {
						assert.Equal(t, c.codec, spec.codec)
					}
					if c.orientation != "" {
						assert.Equal(t, c.orientation, spec.orientation())
					}
				}
			}
		})
	}
}

// Every layer of a set has to share the set's orientation, since the filter is
// matched against the first layer alone.
func TestVideoSpecsAreUniformlyOriented(t *testing.T) {
	for _, specs := range videoSpecs {
		require.NotEmpty(t, specs)
		for _, spec := range specs {
			assert.Equal(t, specs[0].orientation(), spec.orientation(), "set %q", specs[0].prefix)
		}
	}
}

// Asking for a combination nothing provides used to divide by zero.
func TestRandomVideoSpecsRejectsAnImpossibleCombination(t *testing.T) {
	require.Zero(t, matchingSets(vp8Codec, OrientationPortrait), "the combination now exists, pick another")

	specs, err := randomVideoSpecs(vp8Codec, OrientationPortrait)
	assert.Nil(t, specs)
	require.Error(t, err)
	assert.Contains(t, err.Error(), OrientationPortrait)
	assert.Contains(t, err.Error(), vp8Codec)
}

func TestCreateVideoLoopersHonorsTheOrientation(t *testing.T) {
	for _, orientation := range []string{OrientationPortrait, OrientationLandscape} {
		t.Run(orientation, func(t *testing.T) {
			loopers, err := CreateVideoLoopers("high", "", orientation, true)
			require.NoError(t, err)
			require.NotEmpty(t, loopers)

			for _, looper := range loopers {
				layer := looper.ToLayer(0)
				if orientation == OrientationPortrait {
					assert.Greater(t, layer.Height, layer.Width)
				} else {
					assert.Greater(t, layer.Width, layer.Height)
				}
			}
		})
	}
}

// ValidateVideoFilters is what callers that publish from many goroutines check
// before starting, so it has to agree with randomVideoSpecs on every
// combination rather than only on the one the index happens to land on.
func TestValidateVideoFiltersAgreesWithTheSelection(t *testing.T) {
	codecs := []string{"", h264Codec, vp8Codec}
	orientations := []string{"", OrientationLandscape, OrientationPortrait}

	for _, codec := range codecs {
		for _, orientation := range orientations {
			t.Run(codec+"/"+orientation, func(t *testing.T) {
				err := ValidateVideoFilters(codec, orientation)
				_, selectErr := randomVideoSpecs(codec, orientation)

				if matchingSets(codec, orientation) == 0 {
					require.Error(t, err)
					assert.Error(t, selectErr)
				} else {
					require.NoError(t, err)
					assert.NoError(t, selectErr)
				}
			})
		}
	}
}

// Validating must not consume a rotation slot, or callers would skip a video
// for every check.
func TestValidateVideoFiltersLeavesTheRotationAlone(t *testing.T) {
	before := videoIndex.Load()
	require.NoError(t, ValidateVideoFilters("", ""))
	assert.Equal(t, before, videoIndex.Load())
}
