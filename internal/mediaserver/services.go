package mediaserver

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/gena"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

func updateID(id uint32) []gena.Variable {
	return []gena.Variable{{Name: "SystemUpdateID", Value: number(id)}}
}

func number[T int | uint32](n T) string { return strconv.FormatInt(int64(n), 10) }

// fixed is an action with no arguments that always gives the same answer.
func fixed(name, out, variable, value string) upnp.Action {
	return upnp.Action{
		Name: name, Out: []upnp.Argument{{Name: out, Variable: variable}},
		Do: func(*http.Request, map[string]string) ([]string, error) { return []string{value}, nil },
	}
}

func (s *Server) contentDirectory() *upnp.Service {
	// Browse and Search answer in the same way.
	listed := []upnp.Argument{
		{Name: "Result", Variable: "A_ARG_TYPE_Result"}, {Name: "NumberReturned", Variable: "A_ARG_TYPE_Count"},
		{Name: "TotalMatches", Variable: "A_ARG_TYPE_Count"}, {Name: "UpdateID", Variable: "A_ARG_TYPE_UpdateID"},
	}
	page := []upnp.Argument{
		{Name: "Filter", Variable: "A_ARG_TYPE_Filter"}, {Name: "StartingIndex", Variable: "A_ARG_TYPE_Index"},
		{Name: "RequestedCount", Variable: "A_ARG_TYPE_Count"}, {Name: "SortCriteria", Variable: "A_ARG_TYPE_SortCriteria"},
	}
	return &upnp.Service{
		Name: "ContentDirectory", Type: "urn:schemas-upnp-org:service:ContentDirectory:1", ID: "urn:upnp-org:serviceId:ContentDirectory",
		Events: s.directory,
		Variables: []upnp.Variable{
			{Name: "A_ARG_TYPE_ObjectID", Type: "string"},
			{Name: "A_ARG_TYPE_Result", Type: "string"},
			{Name: "A_ARG_TYPE_SearchCriteria", Type: "string"},
			{Name: "A_ARG_TYPE_BrowseFlag", Type: "string", Allowed: []string{browseMetadata, browseChildren}},
			{Name: "A_ARG_TYPE_Filter", Type: "string"},
			{Name: "A_ARG_TYPE_SortCriteria", Type: "string"},
			{Name: "A_ARG_TYPE_Index", Type: "ui4"},
			{Name: "A_ARG_TYPE_Count", Type: "ui4"},
			{Name: "A_ARG_TYPE_UpdateID", Type: "ui4"},
			{Name: "SearchCapabilities", Type: "string"},
			{Name: "SortCapabilities", Type: "string"},
			{Name: "SystemUpdateID", Type: "ui4", Events: true},
		},
		Actions: []upnp.Action{
			fixed("GetSearchCapabilities", "SearchCaps", "SearchCapabilities", strings.Join(searchable, ",")),
			fixed("GetSortCapabilities", "SortCaps", "SortCapabilities", strings.Join(sortable, ",")),
			{
				Name: "GetSystemUpdateID", Out: []upnp.Argument{{Name: "Id", Variable: "SystemUpdateID"}},
				Do: func(r *http.Request, _ map[string]string) ([]string, error) {
					id, err := s.Library.UpdateID(r.Context())
					return []string{number(id)}, err
				},
			},
			{
				Name: "Browse", Out: listed, Do: s.browse,
				In: slices.Concat([]upnp.Argument{
					{Name: "ObjectID", Variable: "A_ARG_TYPE_ObjectID"}, {Name: "BrowseFlag", Variable: "A_ARG_TYPE_BrowseFlag"},
				}, page),
			},
			{
				Name: "Search", Out: listed, Do: s.search,
				In: slices.Concat([]upnp.Argument{
					{Name: "ContainerID", Variable: "A_ARG_TYPE_ObjectID"}, {Name: "SearchCriteria", Variable: "A_ARG_TYPE_SearchCriteria"},
				}, page),
			},
		},
	}
}

// formats lists what we can send, for GetProtocolInfo: every type of file a
// library can hold, by the names that a device knows, and then each media
// profile we ever claim.
func formats(p *device.Profile) string {
	var all []string
	for _, t := range media.MIMETypes() {
		for _, name := range []string{t, p.MIMEType(t)} {
			if f := "http-get:*:" + name + ":*"; !slices.Contains(all, f) {
				all = append(all, f)
			}
		}
	}
	for _, m := range upnp.Profiles {
		all = append(all, "http-get:*:"+m.MIMEType+":DLNA.ORG_PN="+m.Name)
	}
	return strings.Join(append(all, "http-get:*:"+upnp.CaptionType+":*"), ",")
}

// connectionManager says which formats there are. We don't keep track of
// connections, which UPnP has a standard way to say: one with the ID 0.
func (s *Server) connectionManager() *upnp.Service {
	return &upnp.Service{
		Name: "ConnectionManager", Type: "urn:schemas-upnp-org:service:ConnectionManager:1", ID: "urn:upnp-org:serviceId:ConnectionManager",
		Events: s.connections,
		Variables: []upnp.Variable{
			{Name: "SourceProtocolInfo", Type: "string", Events: true},
			{Name: "SinkProtocolInfo", Type: "string", Events: true},
			{Name: "CurrentConnectionIDs", Type: "string", Events: true},
			{Name: "A_ARG_TYPE_ConnectionStatus", Type: "string", Allowed: []string{
				"OK", "ContentFormatMismatch", "InsufficientBandwidth", "UnreliableChannel", "Unknown",
			}},
			{Name: "A_ARG_TYPE_ConnectionManager", Type: "string"},
			{Name: "A_ARG_TYPE_Direction", Type: "string", Allowed: []string{"Input", "Output"}},
			{Name: "A_ARG_TYPE_ProtocolInfo", Type: "string"},
			{Name: "A_ARG_TYPE_ConnectionID", Type: "i4"},
			{Name: "A_ARG_TYPE_AVTransportID", Type: "i4"},
			{Name: "A_ARG_TYPE_RcsID", Type: "i4"},
		},
		Actions: []upnp.Action{
			{
				Name: "GetProtocolInfo", Out: []upnp.Argument{{Name: "Source", Variable: "SourceProtocolInfo"}, {Name: "Sink", Variable: "SinkProtocolInfo"}},
				Do: func(r *http.Request, _ map[string]string) ([]string, error) {
					return []string{formats(visitor(r).Profile), ""}, nil
				},
			},
			fixed("GetCurrentConnectionIDs", "ConnectionIDs", "CurrentConnectionIDs", "0"),
			{
				Name: "GetCurrentConnectionInfo", In: []upnp.Argument{{Name: "ConnectionID", Variable: "A_ARG_TYPE_ConnectionID"}},
				Out: []upnp.Argument{
					{Name: "RcsID", Variable: "A_ARG_TYPE_RcsID"}, {Name: "AVTransportID", Variable: "A_ARG_TYPE_AVTransportID"},
					{Name: "ProtocolInfo", Variable: "A_ARG_TYPE_ProtocolInfo"}, {Name: "PeerConnectionManager", Variable: "A_ARG_TYPE_ConnectionManager"},
					{Name: "PeerConnectionID", Variable: "A_ARG_TYPE_ConnectionID"}, {Name: "Direction", Variable: "A_ARG_TYPE_Direction"},
					{Name: "Status", Variable: "A_ARG_TYPE_ConnectionStatus"},
				},
				Do: func(_ *http.Request, in map[string]string) ([]string, error) {
					if in["ConnectionID"] != "0" {
						return nil, &upnp.Error{Code: 706, Description: "Invalid connection reference"}
					}
					return []string{"-1", "-1", "", "", "-1", "Output", "Unknown"}, nil
				},
			},
		},
	}
}

// registrar is a service that some Microsoft devices ask for permission
// before they browse. Everyone on the network has it.
func registrar() *upnp.Service {
	device := []upnp.Argument{{Name: "DeviceID", Variable: "A_ARG_TYPE_DeviceID"}}
	allowed := func(name string) upnp.Action {
		a := fixed(name, "Result", "A_ARG_TYPE_Result", "1")
		a.In = device
		return a
	}
	register := fixed("RegisterDevice", "RegistrationRespMsg", "A_ARG_TYPE_RegistrationRespMsg", "")
	register.In = []upnp.Argument{{Name: "RegistrationReqMsg", Variable: "A_ARG_TYPE_RegistrationReqMsg"}}
	return &upnp.Service{
		Name: "MediaReceiverRegistrar", Type: "urn:microsoft.com:service:X_MS_MediaReceiverRegistrar:1",
		ID: "urn:microsoft.com:serviceId:X_MS_MediaReceiverRegistrar",
		Variables: []upnp.Variable{
			{Name: "A_ARG_TYPE_DeviceID", Type: "string"},
			{Name: "A_ARG_TYPE_Result", Type: "int"},
			{Name: "A_ARG_TYPE_RegistrationReqMsg", Type: "bin.base64"},
			{Name: "A_ARG_TYPE_RegistrationRespMsg", Type: "bin.base64"},
		},
		Actions: []upnp.Action{allowed("IsAuthorized"), allowed("IsValidated"), register},
	}
}
