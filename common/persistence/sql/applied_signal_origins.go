package sql

import (
	"fmt"

	"go.uber.org/thriftrw/wire"

	shared "github.com/uber/cadence/.gen/go/shared"
	"github.com/uber/cadence/common/codec"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/common/types/mapper/thrift"
)

const appliedSignalOriginsEncoding = string(constants.EncodingTypeThriftRW)

func encodeAppliedSignalOrigins(origins []types.HistoryEventReference) ([]byte, error) {
	entries := make([]wire.Value, 0, len(origins))
	for _, origin := range origins {
		entry, err := thrift.FromHistoryEventReference(&origin).ToWire()
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	list := wire.NewValueList(wire.ValueListFromSlice(wire.TStruct, entries))
	return codec.NewThriftRWEncoder().EncodeWire(wire.NewValueStruct(wire.Struct{
		Fields: []wire.Field{{ID: 1, Value: list}},
	}))
}

func decodeAppliedSignalOrigins(data []byte, encoding *string) ([]types.HistoryEventReference, error) {
	if encoding == nil || *encoding != appliedSignalOriginsEncoding {
		return nil, fmt.Errorf("unsupported applied signal origins encoding")
	}
	value, err := codec.NewThriftRWEncoder().DecodeWire(data)
	if err != nil {
		return nil, err
	}
	for _, field := range value.GetStruct().Fields {
		if field.ID != 1 || field.Value.Type() != wire.TList {
			continue
		}
		list := field.Value.GetList()
		defer list.Close()
		origins := make([]types.HistoryEventReference, 0, list.Size())
		err := list.ForEach(func(value wire.Value) error {
			var ref shared.HistoryEventReference
			if err := ref.FromWire(value); err != nil {
				return err
			}
			origins = append(origins, *thrift.ToHistoryEventReference(&ref))
			return nil
		})
		return origins, err
	}
	return nil, fmt.Errorf("missing applied signal origins list")
}
