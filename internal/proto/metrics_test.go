package proto_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	pb "github.com/mgfan1/go-metrics/internal/proto"
)

func TestWireFormatMatchesContract(t *testing.T) {
	req := pb.UpdateMetricsRequest_builder{Metrics: []*pb.Metric{
		pb.Metric_builder{Id: "Alloc", Type: pb.Metric_GAUGE, Value: proto.Float64(1.5)}.Build(),
		pb.Metric_builder{Id: "PollCount", Type: pb.Metric_COUNTER, Delta: proto.Int64(3)}.Build(),
	}}.Build()

	got, err := proto.Marshal(req)
	require.NoError(t, err)

	var gauge []byte
	gauge = protowire.AppendTag(gauge, 1, protowire.BytesType)
	gauge = protowire.AppendString(gauge, "Alloc")
	gauge = protowire.AppendTag(gauge, 4, protowire.Fixed64Type)
	gauge = protowire.AppendFixed64(gauge, math.Float64bits(1.5))

	var counter []byte
	counter = protowire.AppendTag(counter, 1, protowire.BytesType)
	counter = protowire.AppendString(counter, "PollCount")
	counter = protowire.AppendTag(counter, 2, protowire.VarintType)
	counter = protowire.AppendVarint(counter, 1)
	counter = protowire.AppendTag(counter, 3, protowire.VarintType)
	counter = protowire.AppendVarint(counter, 3)

	var want []byte
	for _, m := range [][]byte{gauge, counter} {
		want = protowire.AppendTag(want, 1, protowire.BytesType)
		want = protowire.AppendBytes(want, m)
	}
	assert.Equal(t, want, got)

	decoded := &pb.UpdateMetricsRequest{}
	require.NoError(t, proto.Unmarshal(got, decoded))
	assert.True(t, proto.Equal(req, decoded))
}

func TestZeroValueKeepsPresence(t *testing.T) {
	zero, err := proto.Marshal(pb.Metric_builder{Id: "Alloc", Type: pb.Metric_GAUGE, Value: proto.Float64(0)}.Build())
	require.NoError(t, err)

	var want []byte
	want = protowire.AppendTag(want, 1, protowire.BytesType)
	want = protowire.AppendString(want, "Alloc")
	want = protowire.AppendTag(want, 4, protowire.Fixed64Type)
	want = protowire.AppendFixed64(want, math.Float64bits(0))
	assert.Equal(t, want, zero)

	got := &pb.Metric{}
	require.NoError(t, proto.Unmarshal(zero, got))
	assert.True(t, got.HasValue())
	assert.Zero(t, got.GetValue())

	missing, err := proto.Marshal(pb.Metric_builder{Id: "Alloc", Type: pb.Metric_GAUGE}.Build())
	require.NoError(t, err)

	got = &pb.Metric{}
	require.NoError(t, proto.Unmarshal(missing, got))
	assert.False(t, got.HasValue())
}
