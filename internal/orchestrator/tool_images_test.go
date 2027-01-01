package orchestrator

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/testutil"
)

type mockToolImages struct{ mock.Mock }

func (m *mockToolImages) Save(channelID, data string) (string, error) {
	args := m.Called(channelID, data)
	return args.String(0), args.Error(1)
}

func (m *mockToolImages) Sweep(ctx context.Context, exists func(ctx context.Context, channelID string) (bool, error)) error {
	return m.Called(ctx, exists).Error(0)
}

func TestSaveToolImages(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	require.Nil(t, saveToolImages(nil, "ch1", []string{"x"}, logger))

	images := new(mockToolImages)
	images.On("Save", "ch1", "one").Return("1.png", nil)
	images.On("Save", "ch1", "bad").Return("", errors.New("unsupported"))
	images.On("Save", "ch1", "two").Return("2.png", nil)
	names := saveToolImages(images, "ch1", []string{"one", "bad", "two"}, logger)
	require.Equal(t, []string{"1.png", "2.png"}, names)
	require.Equal(t, map[string]string{db.TagImages: "1.png,2.png"}, imageTags(names))
	require.Nil(t, imageTags(nil))
}

func TestSweepDeletesImagesOfGoneChannels(t *testing.T) {
	for _, sweepErr := range []error{nil, errors.New("busy")} {
		store := new(testutil.MockStore)
		store.On("GetChannel", mock.Anything, "here").Return(&db.Channel{ChannelID: "here"}, nil)
		store.On("GetChannel", mock.Anything, "gone").Return(nil, nil)
		store.On("GetChannel", mock.Anything, "unknown").Return(nil, errors.New("db down"))
		images := new(mockToolImages)
		images.On("Sweep", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
			exists := args.Get(1).(func(context.Context, string) (bool, error))
			for id, want := range map[string]bool{"here": true, "gone": false} {
				found, err := exists(t.Context(), id)
				require.NoError(t, err)
				require.Equal(t, want, found)
			}
			_, err := exists(t.Context(), "unknown")
			require.Error(t, err)
		}).Return(sweepErr)
		o := &Orchestrator{store: store, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
		o.SetToolImages(images)
		o.SweepLiveSessions(t.Context())
		images.AssertExpectations(t)
	}
}
