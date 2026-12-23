package container

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	containertypes "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/registry"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func (s *ClientSuite) TestImageList() {
	ctx := context.Background()

	s.api.On("ImageList", ctx, mock.MatchedBy(func(opts image.ListOptions) bool {
		return opts.Filters.Get("reference")[0] == "my-image:latest"
	})).Return([]image.Summary{
		{ID: "sha256:aaa"},
		{ID: "sha256:bbb"},
	}, nil)

	ids, err := s.client.ImageList(ctx, "my-image:latest")
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"sha256:aaa", "sha256:bbb"}, ids)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestImageListEmpty() {
	ctx := context.Background()

	s.api.On("ImageList", ctx, mock.Anything).Return([]image.Summary{}, nil)

	ids, err := s.client.ImageList(ctx, "nonexistent:latest")
	require.NoError(s.T(), err)
	require.Empty(s.T(), ids)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestImageListError() {
	ctx := context.Background()

	s.api.On("ImageList", ctx, mock.Anything).Return([]image.Summary(nil), errors.New("list failed"))

	ids, err := s.client.ImageList(ctx, "my-image:latest")
	require.Error(s.T(), err)
	require.Nil(s.T(), ids)
	require.Contains(s.T(), err.Error(), "list failed")
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestImageDigest() {
	const digest = "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	s.api.On("DistributionInspect", mock.Anything, "a:1", "").
		Return(registry.DistributionInspect{Descriptor: ocispec.Descriptor{Digest: digest}}, nil)
	s.api.On("DistributionInspect", mock.Anything, "b:2", "").
		Return(registry.DistributionInspect{}, errors.New("denied"))

	got, err := s.client.ImageDigest(context.Background(), "a:1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), digest, got)

	_, err = s.client.ImageDigest(context.Background(), "b:2")
	require.EqualError(s.T(), err, "getting the digest of b:2: denied")
}

func (s *ClientSuite) TestImagePull() {
	tests := []struct {
		name    string
		body    io.ReadCloser
		apiErr  error
		wantErr string
	}{
		{name: "pulled", body: io.NopCloser(strings.NewReader(`{"status":"Pulling"}` + "\n" + `{"status":"Done"}`))},
		{name: "refused", apiErr: errors.New("denied"), wantErr: "pulling my-image:latest: denied"},
		{name: "error in the stream", body: io.NopCloser(strings.NewReader(`{"status":"Pulling"}{"error":"unexpected EOF from registry"}`)), wantErr: "unexpected EOF from registry"},
		{name: "broken stream", body: io.NopCloser(&errReader{err: errors.New("read error")}), wantErr: "read error"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			var body any
			if tt.body != nil {
				body = tt.body
			}
			s.api.On("ImagePull", mock.Anything, "my-image:latest", image.PullOptions{}).Return(body, tt.apiErr)

			err := s.client.ImagePull(context.Background(), "my-image:latest", time.Minute)
			if tt.wantErr == "" {
				require.NoError(s.T(), err)
			} else {
				require.ErrorContains(s.T(), err, tt.wantErr)
			}
			s.api.AssertExpectations(s.T())
		})
	}
}

// ctxReader blocks until its context ends, like the body of a pull whose
// connection hangs.
type ctxReader struct{ ctx context.Context }

func (r ctxReader) Read([]byte) (int, error) {
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

func (s *ClientSuite) TestImagePullStalled() {
	call := s.api.On("ImagePull", mock.Anything, "my-image:latest", image.PullOptions{})
	call.RunFn = func(args mock.Arguments) {
		body := io.MultiReader(strings.NewReader(`{"status":"Pulling"}`), ctxReader{args.Get(0).(context.Context)})
		call.ReturnArguments = mock.Arguments{io.NopCloser(body), nil}
	}

	err := s.client.ImagePull(context.Background(), "my-image:latest", time.Millisecond)
	require.EqualError(s.T(), err, "pulling my-image:latest: no progress for 1ms")
}

func (s *ClientSuite) TestImageTag() {
	for _, apiErr := range []error{nil, errors.New("no such image")} {
		s.SetupTest()
		s.api.On("ImageTag", mock.Anything, "a:1", "b:2").Return(apiErr)
		err := s.client.ImageTag(context.Background(), "a:1", "b:2")
		if apiErr == nil {
			require.NoError(s.T(), err)
		} else {
			require.EqualError(s.T(), err, "tagging a:1 as b:2: no such image")
		}
	}
}

func (s *ClientSuite) TestContainerList() {
	ctx := context.Background()

	s.api.On("ContainerList", ctx, mock.MatchedBy(func(opts containertypes.ListOptions) bool {
		return !opts.All && opts.Filters.Get("label")[0] == "app=loop-agent"
	})).Return([]containertypes.Summary{
		{ID: "cid-1"},
		{ID: "cid-2"},
	}, nil)

	ids, err := s.client.ContainerList(ctx, "app", "loop-agent")
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"cid-1", "cid-2"}, ids)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerListEmpty() {
	ctx := context.Background()

	s.api.On("ContainerList", ctx, mock.Anything).Return([]containertypes.Summary{}, nil)

	ids, err := s.client.ContainerList(ctx, "app", "loop-agent")
	require.NoError(s.T(), err)
	require.Empty(s.T(), ids)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerListError() {
	ctx := context.Background()

	s.api.On("ContainerList", ctx, mock.Anything).Return([]containertypes.Summary(nil), errors.New("list failed"))

	ids, err := s.client.ContainerList(ctx, "app", "loop-agent")
	require.Error(s.T(), err)
	require.Nil(s.T(), ids)
	require.Contains(s.T(), err.Error(), "list failed")
	s.api.AssertExpectations(s.T())
}
