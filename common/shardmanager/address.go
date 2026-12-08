package shardmanager

import (
	"fmt"
	"net"
	"strconv"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"

	"github.com/uber/cadence/common/membership"
)

// Keys of the address metadata an executor sends to the shard manager
const (
	MetadataKeyTChannelPort = membership.PortTchannel
	MetadataKeyGRPCPort     = membership.PortGRPC
	MetadataKeyHostIP       = "hostIP"
)

// ExecutorMetadata encodes the address an executor sends to the shard manager
func ExecutorMetadata(hostIP string, tchannelPort, grpcPort uint16) map[string]string {
	return map[string]string{
		MetadataKeyHostIP:       hostIP,
		MetadataKeyTChannelPort: strconv.Itoa(int(tchannelPort)),
		MetadataKeyGRPCPort:     strconv.Itoa(int(grpcPort)),
	}
}

// HostInfoFromOwner decodes the address metadata of a shard owner
func HostInfoFromOwner(owner *spectatorclient.ShardOwner) (membership.HostInfo, error) {
	if owner == nil {
		return membership.HostInfo{}, fmt.Errorf("shard owner is nil")
	}

	hostIP := owner.Metadata[MetadataKeyHostIP]
	if hostIP == "" {
		return membership.HostInfo{}, fmt.Errorf("executor %q: %s not found in metadata", owner.ExecutorID, MetadataKeyHostIP)
	}

	portMap := make(membership.PortMap)
	for _, key := range []string{MetadataKeyTChannelPort, MetadataKeyGRPCPort} {
		value, ok := owner.Metadata[key]
		if !ok {
			continue
		}
		port, err := strconv.ParseUint(value, 10, 16)
		if err != nil {
			return membership.HostInfo{}, fmt.Errorf("executor %q: invalid %s port %q: %w", owner.ExecutorID, key, value, err)
		}
		portMap[key] = uint16(port)
	}

	tchannelPort, ok := portMap[MetadataKeyTChannelPort]
	if !ok {
		return membership.HostInfo{}, fmt.Errorf("executor %q: %s port not found in metadata", owner.ExecutorID, MetadataKeyTChannelPort)
	}

	address := net.JoinHostPort(hostIP, strconv.Itoa(int(tchannelPort)))
	return membership.NewDetailedHostInfo(address, owner.ExecutorID, portMap), nil
}
