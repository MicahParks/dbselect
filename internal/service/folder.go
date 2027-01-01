package service

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/folder"
)

// FolderService chooses the folder that keeps what is saved as files, and moves it there and back.
type FolderService struct {
	store  *config.Store
	folder *folder.Folder
	charts *chart.Store
	l      *slog.Logger
}

var _ dbselectv1connect.FolderServiceHandler = (*FolderService)(nil)

func NewFolder(store *config.Store, files *folder.Folder, charts *chart.Store, l *slog.Logger) *FolderService {
	return &FolderService{store: store, folder: files, charts: charts, l: l}
}

var (
	fileStates = map[folder.State]dbselectv1.FileState{
		folder.Read:     dbselectv1.FileState_FILE_STATE_UNSPECIFIED,
		folder.Conflict: dbselectv1.FileState_FILE_STATE_CONFLICT,
		folder.Broken:   dbselectv1.FileState_FILE_STATE_BROKEN,
		folder.Newer:    dbselectv1.FileState_FILE_STATE_NEWER,
		folder.Unread:   dbselectv1.FileState_FILE_STATE_UNREAD,
	}
	folderStatuses = map[folder.Status]dbselectv1.FolderStatus{
		folder.Unused:   dbselectv1.FolderStatus_FOLDER_STATUS_UNSPECIFIED,
		folder.Ready:    dbselectv1.FolderStatus_FOLDER_STATUS_READY,
		folder.ReadOnly: dbselectv1.FolderStatus_FOLDER_STATUS_READ_ONLY,
		folder.Missing:  dbselectv1.FolderStatus_FOLDER_STATUS_MISSING,
	}
)

func fileProto(f *folder.File) *dbselectv1.FolderFile {
	if f == nil {
		return nil
	}
	return dbselectv1.FolderFile_builder{
		Path:        proto.String(f.Path),
		Revision:    proto.String(f.Revision),
		Kind:        proto.String(f.Kind),
		Engine:      f.Engine.Enum(),
		Connections: f.Connections,
		State:       fileStates[f.State].Enum(),
		Problem:     proto.String(f.Problem),
	}.Build()
}

func queryFileProto(q folder.Query) *dbselectv1.SavedQuery {
	return dbselectv1.SavedQuery_builder{
		Id:   proto.String(q.Path),
		Name: proto.String(q.Name),
		Sql:  proto.String(q.SQL),
		File: fileProto(&q.File),

		Across: proto.Bool(q.Engine == dbselectv1.Engine_ENGINE_ACROSS),
	}.Build()
}

// placeOf is where a request keeps what it saves, nil for the config file.
func placeOf(set bool, p *dbselectv1.FilePlace) *folder.Place {
	if !set {
		return nil
	}
	return &folder.Place{Subfolder: p.GetSubfolder(), Kind: strings.TrimSpace(p.GetKind()), Engine: p.GetEngine()}
}

func folderProto(list folder.Listing) *dbselectv1.Folder {
	b := dbselectv1.Folder_builder{
		Path:           proto.String(list.Root),
		Status:         folderStatuses[list.Status].Enum(),
		Notes:          list.Notes,
		Git:            proto.Bool(list.Root != "" && folder.InRepository(list.Root)),
		QueryCount:     proto.Uint32(uint32(len(list.Queries))),
		ChartCount:     proto.Uint32(uint32(len(list.Charts))),
		DashboardCount: proto.Uint32(uint32(len(list.Dashboards))),
		Subfolders:     list.Subfolders,
	}
	each := func(f folder.File) {
		if f.Problem != "" {
			b.Mending = append(b.Mending, fileProto(&f))
		}
		if f.Kind == "" {
			return
		}
		i := slices.IndexFunc(b.Kinds, func(k *dbselectv1.FolderKind) bool { return strings.EqualFold(k.GetKind(), f.Kind) })
		if i < 0 {
			i = len(b.Kinds)
			b.Kinds = append(b.Kinds, dbselectv1.FolderKind_builder{Kind: proto.String(f.Kind)}.Build())
		}
		k := b.Kinds[i]
		k.SetFileCount(k.GetFileCount() + 1)
		for _, name := range f.Connections {
			if !slices.Contains(k.GetConnections(), name) {
				k.SetConnections(append(k.GetConnections(), name))
			}
		}
	}
	for _, q := range list.Queries {
		each(q.File)
	}
	for _, c := range list.Charts {
		each(c.File)
	}
	for _, d := range list.Dashboards {
		each(d.File)
	}
	for _, f := range list.Stays() {
		b.Staying = append(b.Staying, f.Path)
	}
	return b.Build()
}

func (s *FolderService) GetFolder(_ context.Context, _ *dbselectv1.GetFolderRequest) (*dbselectv1.GetFolderResponse, error) {
	return dbselectv1.GetFolderResponse_builder{Folder: folderProto(s.folder.List())}.Build(), nil
}

func (s *FolderService) SetFolder(ctx context.Context, req *dbselectv1.SetFolderRequest) (*dbselectv1.SetFolderResponse, error) {
	if err := s.folder.Set(req.GetPath(), req.GetCreate()); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	list := s.folder.List()
	s.l.InfoContext(ctx, "folder set",
		"used", list.Root != "",
		"queries", len(list.Queries),
		"charts", len(list.Charts),
		"dashboards", len(list.Dashboards),
	)
	return dbselectv1.SetFolderResponse_builder{Folder: folderProto(list)}.Build(), nil
}

func (s *FolderService) PlanMoveToFolder(_ context.Context, _ *dbselectv1.PlanMoveToFolderRequest) (*dbselectv1.PlanMoveToFolderResponse, error) {
	b := dbselectv1.PlanMoveToFolderResponse_builder{UnsavedCount: proto.Uint32(uint32(s.charts.Unsaved()))}
	for _, item := range s.folder.Plan() {
		b.Items = append(b.Items, dbselectv1.MoveItem_builder{
			Id:         proto.String(item.ID),
			Name:       proto.String(item.Name),
			Connection: proto.String(item.Connection),
			Path:       proto.String(item.Path),
			Problem:    proto.String(item.Problem),
			Beside:     proto.String(item.Beside),
			Renamed:    proto.Bool(item.Renamed),
		}.Build())
	}
	return b.Build(), nil
}

func (s *FolderService) MoveToFolder(ctx context.Context, req *dbselectv1.MoveToFolderRequest) (*dbselectv1.MoveToFolderResponse, error) {
	moved, left, ids, err := s.folder.MoveIn(folder.Choice{
		IDs:    req.GetIds(),
		Kinds:  req.GetKinds(),
		Every:  req.GetEveryConnection(),
		Beside: req.GetBeside(),
	})
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.charts.Renumbered(ids)
	s.l.InfoContext(ctx, "saved work moved into the folder",
		"moved", moved,
		"left", left,
	)
	return dbselectv1.MoveToFolderResponse_builder{MovedCount: proto.Uint32(uint32(moved)), LeftCount: proto.Uint32(uint32(left))}.Build(), nil
}

func (s *FolderService) MoveToConfig(ctx context.Context, _ *dbselectv1.MoveToConfigRequest) (*dbselectv1.MoveToConfigResponse, error) {
	moved, err := s.folder.MoveOut()
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "saved work moved into the config file",
		"moved", moved,
	)
	return dbselectv1.MoveToConfigResponse_builder{MovedCount: proto.Uint32(uint32(moved))}.Build(), nil
}

func (s *FolderService) SetConnectionKind(ctx context.Context, req *dbselectv1.SetConnectionKindRequest) (*dbselectv1.SetConnectionKindResponse, error) {
	if err := s.folder.SetKind(req.GetConnection(), req.GetKind()); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "connection given a kind",
		"connection", req.GetConnection(),
	)
	return &dbselectv1.SetConnectionKindResponse{}, nil
}

func (s *FolderService) MoveQueryFile(ctx context.Context, req *dbselectv1.MoveQueryFileRequest) (*dbselectv1.MoveQueryFileResponse, error) {
	q, err := s.folder.MoveQuery(req.GetId(), req.GetRevision(), req.GetName(), req.GetSubfolder())
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "saved query moved in the folder")
	return dbselectv1.MoveQueryFileResponse_builder{Id: proto.String(q.Path)}.Build(), nil
}
