package room

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/google/uuid"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

const (
	defaultMaxInstanceMembers = 8
	defaultMaxRoomsPerProcess = 64
)

func (r *Room) maxInstanceMembers() int {
	if g := r.global(); g != nil && g.MaxInstanceMembers > 0 {
		return int(g.MaxInstanceMembers)
	}
	return defaultMaxInstanceMembers
}

func (r *Room) maxRoomsPerProcess() int {
	if g := r.global(); g != nil && g.MaxRoomsPerProcess > 0 {
		return int(g.MaxRoomsPerProcess)
	}
	return defaultMaxRoomsPerProcess
}

// CreateReq 创建实例房（可空）。
type CreateReq struct{}

// CreateResponse 创建结果；serverId 仍返回，客户端可一并带回，但路由以目录 owner 为准。
type CreateResponse struct {
	Code     int    `json:"code"`
	Result   string `json:"result"`
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
}

// EnterReq 加入实例房。路由按 roomId 查目录；可选 serverId 须与目录 owner 一致。
type EnterReq struct {
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
}

// ExitReq 离开实例房。roomId 可省略，此时用会话当前实例房；路由按该 roomId 查目录。serverId 可选，语义同 EnterReq。
type ExitReq struct {
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
}

// SayReq 实例房内发言。serverId 可选，语义同 EnterReq。
type SayReq struct {
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
	Content  string `json:"content"`
}

// LookupReq 按 roomId 查 owner serverId。
type LookupReq struct {
	RoomID string `json:"roomId"`
}

// LookupResponse 查房结果。
type LookupResponse struct {
	Code     int    `json:"code"`
	Result   string `json:"result"`
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
}

// KickReq 房主踢人。uid 为被踢玩家；roomId 可省略，此时用会话当前实例房并按目录路由。serverId 可选。
type KickReq struct {
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
	UID      string `json:"uid"`
}

// KickedPush 被踢玩家收到的通知。
type KickedPush struct {
	RoomID string `json:"roomId"`
	UID    string `json:"uid"`
}

func sessionInstRoomID(s interface{ Get(string) interface{} }) string {
	if v := s.Get(SessionInstRoomID); v != nil {
		if id, ok := v.(string); ok {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

func sessionInstLeaveRoomID(s interface{ Get(string) interface{} }) string {
	if v := s.Get(SessionInstLeaveRoomID); v != nil {
		if id, ok := v.(string); ok {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

func clearSessionInstanceBind(s session.Session) {
	_ = s.Set(SessionInstRoomID, "")
	_ = s.Set(SessionInstServerID, "")
}

// sessionLeavePending 返回会话上全部待补退的实例房，兼容只写了单房 SessionInstLeaveRoomID 的旧会话。
func sessionLeavePending(s interface{ Get(string) interface{} }) []string {
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	add(sessionInstLeaveRoomID(s))
	switch v := s.Get(SessionInstLeaveRoomIDs).(type) {
	case []string:
		for _, id := range v {
			add(id)
		}
	case []interface{}:
		// 经 connector 转发的会话数据由 JSON 解码。
		for _, item := range v {
			if id, ok := item.(string); ok {
				add(id)
			}
		}
	}
	return ids
}

// setSessionLeavePending 把第一间房写在 SessionInstLeaveRoomID，其余写在 SessionInstLeaveRoomIDs。
func setSessionLeavePending(s session.Session, ids []string) error {
	first := ""
	rest := []string{}
	if len(ids) > 0 {
		first = ids[0]
		rest = append(rest, ids[1:]...)
	}
	if err := s.Set(SessionInstLeaveRoomID, first); err != nil {
		return err
	}
	if len(rest) == 0 && s.Get(SessionInstLeaveRoomIDs) == nil {
		return nil
	}
	return s.Set(SessionInstLeaveRoomIDs, rest)
}

func markSessionLeavePending(s session.Session, roomID string) {
	if roomID == "" {
		return
	}
	ids := sessionLeavePending(s)
	if slices.Contains(ids, roomID) {
		return
	}
	_ = setSessionLeavePending(s, append(ids, roomID))
}

func clearSessionLeavePending(s session.Session, roomID string) {
	_ = dropSessionLeavePending(s, roomID)
}

func dropSessionLeavePending(s session.Session, roomID string) error {
	if roomID == "" {
		return setSessionLeavePending(s, nil)
	}
	ids := sessionLeavePending(s)
	if !slices.Contains(ids, roomID) {
		return nil
	}
	return setSessionLeavePending(s, slices.DeleteFunc(ids, func(id string) bool { return id == roomID }))
}

// reconcileLeaveMarkerAfterSuccessfulBind 成功 Create/Enter 后处理上一次失败回滚留下的断线补退标记。
// 当前房已写入 SessionInstRoomID。标记指向刚进入的同一间房时可以清掉，断线仍按当前绑定退组。
// 标记指向另一间房且玩家仍是该房 leftover 成员时必须保留，以便断线补退。
// 只有玩家已不在标记房间时才清掉陈旧标记并 PushToFront，集群断线读的是 connector 会话。
// Group 已删除（ErrGroupNotFound）视为不在该房；其他 GroupContainsMember 错误保留标记，避免误丢 leftover 补退。
// 会话上的每间待补退房间分别按此规则处理。失败回滚仍由 unbindInstanceMember 留下补退标记，不得走这条路径。
// 推送失败时恢复本地标记并返回错误，由调用方回滚本次绑定。
func (r *Room) reconcileLeaveMarkerAfterSuccessfulBind(ctx context.Context, s session.Session) error {
	if r == nil || s == nil {
		return nil
	}
	pending := sessionLeavePending(s)
	if len(pending) == 0 {
		return nil
	}
	cur := sessionInstRoomID(s)
	var keep []string
	for _, leaveID := range pending {
		if leaveID == cur {
			continue
		}
		if in, err := r.containsInstanceMember(ctx, leaveID, s.UID()); err != nil || in {
			keep = append(keep, leaveID)
		}
	}
	if len(keep) == len(pending) {
		return nil
	}
	_ = setSessionLeavePending(s, keep)
	if err := pushSession(ctx, s); err != nil {
		_ = setSessionLeavePending(s, pending)
		return err
	}
	return nil
}

func (r *Room) serverMismatch(want string) bool {
	want = strings.TrimSpace(want)
	return want != "" && want != r.app.GetServerID()
}

// reclaimIfEmpty 在 instMu 下调用：仅当成员计数明确为 0 时回收空房。
// GroupCountMembers 出错时不删（避免瞬时 etcd 故障误杀有人房间）。
// 目录删除失败时保留 registry 与 Group，避免目录仍指向本进程但本机已忘掉该房。
// 成功删除目录键后才 GroupDelete 并丢掉 registry；续租不得回写已回收的 roomId。
func (r *Room) reclaimIfEmpty(ctx context.Context, roomID string) {
	if roomID == "" || !r.owned.has(roomID) {
		return
	}
	group := InstanceGroup(roomID)
	n, err := r.app.GroupCountMembers(ctx, group)
	if err != nil || n > 0 {
		return
	}
	if r.loc != nil {
		if err := r.loc.Delete(ctx, roomID); err != nil {
			log.Printf("room: reclaim %s delete directory key failed: %v", roomID, err)
			return
		}
	}
	r.dropInstanceGroup(ctx, "reclaim", roomID, group)
	r.owned.remove(roomID)
}

// dropInstanceGroup 删除实例房 Group 及其索引；失败只记日志，Group 已不存在视为成功。
// Group 删除失败时保留索引，由后台清理重试。
func (r *Room) dropInstanceGroup(ctx context.Context, op, roomID, group string) {
	if err := r.app.GroupDelete(ctx, group); err != nil && !errors.Is(err, constants.ErrGroupNotFound) {
		log.Printf("room: %s delete group %s failed: %v", op, group, err)
		return
	}
	r.unindexInstanceGroup(ctx, op, roomID)
}

func (r *Room) reclaimEmptyOwned(ctx context.Context) {
	for _, id := range r.owned.ids() {
		r.reclaimIfEmpty(ctx, id)
	}
}

// rollbackCreatedRoom 在 Create 可能已写入目录后回滚（PutOwned 报错、入组失败，或入组后取成员列表失败）。
// 先删目录键；删除失败则保留 registry 与 Group，避免 lookup 打到本进程已丢掉的房。
// 成功删除目录键（或键本就不存在）后才 GroupDelete 并丢掉 registry。
func (r *Room) rollbackCreatedRoom(ctx context.Context, roomID, group string) {
	if r.loc != nil {
		if err := r.loc.Delete(ctx, roomID); err != nil {
			log.Printf("room: rollback %s delete directory key failed: %v", roomID, err)
			return
		}
	}
	r.dropInstanceGroup(ctx, "rollback", roomID, group)
	r.owned.remove(roomID)
}

// unbindInstanceMember 清掉失败的 Create/Enter 后仍绑在该玩家上的会话与 uidRoom，并尽量退组。
// 先 GroupRemoveMember，再解开当前房绑定，避免断线钩子在解绑之后看不到 roomId。
// Create 必须在 rollbackCreatedRoom 之前调用：失败响应不得让客户端收不到 roomId 却仍被 409 挡住。
// Enter 只退该加入者，不删仍有既有成员的房间。退组失败时仍清本地绑定，把该房加入会话补退列表，并在本进程登记 leftover 成员供后台补退；房间继续由本进程持有。
// 成员已不在（ErrMemberNotFound）或 Group 已删除（ErrGroupNotFound）视为已退组，不留补退标记。
// 解绑推送失败时撤销该 uid 对本房的绑定并返回错误，connector 上残留的旧绑定不得再授权。
func (r *Room) unbindInstanceMember(ctx context.Context, s session.Session, uid, roomID, group string) error {
	removeErr := r.app.GroupRemoveMember(ctx, group, uid)
	if r.uidRoom[uid] == roomID {
		delete(r.uidRoom, uid)
	}
	clearSessionInstanceBind(s)
	if removeErr != nil && !memberGone(removeErr) {
		markSessionLeavePending(s, roomID)
		r.owned.addLeftover(roomID, uid)
	} else {
		clearSessionLeavePending(s, roomID)
		r.owned.dropLeftover(roomID, uid)
	}
	return r.pushUnbind(ctx, s, roomID)
}

// containsInstanceMember 查询玩家是否在实例房 Group 内；Group 已删除（ErrGroupNotFound）视为非成员。
// 其他错误原样返回，由调用方保留现有状态。
func (r *Room) containsInstanceMember(ctx context.Context, roomID, uid string) (bool, error) {
	in, err := r.app.GroupContainsMember(ctx, InstanceGroup(roomID), uid)
	if errors.Is(err, constants.ErrGroupNotFound) {
		return false, nil
	}
	return in, err
}

// clearStaleUID 若 uidRoom 指向的房已明确不含该 uid，清掉陈旧映射（断线退组、被踢或房间已回收后）。
// GroupContainsMember 出现 ErrGroupNotFound 以外的错误时保留映射（避免瞬时故障误放行二次进房）。
func (r *Room) clearStaleUID(ctx context.Context, uid string) {
	rid, ok := r.uidRoom[uid]
	if !ok || rid == "" {
		return
	}
	in, err := r.containsInstanceMember(ctx, rid, uid)
	if err != nil {
		return
	}
	if !in {
		delete(r.uidRoom, uid)
	}
}

// forgetIfLeft 若会话仍记着某实例房但已不在组内（被踢 / 断线 / 房间已回收），清掉标记以免永久 409。
// GroupContainsMember 出现 ErrGroupNotFound 以外的错误时保留会话绑定。
// 清理结果推送失败时恢复本地快照并返回错误，调用方不得继续 Create/Enter。
func (r *Room) forgetIfLeft(ctx context.Context, s session.Session) error {
	cur := sessionInstRoomID(s)
	if cur == "" {
		return nil
	}
	in, err := r.containsInstanceMember(ctx, cur, s.UID())
	if err != nil || in {
		return nil
	}
	if r.uidRoom[s.UID()] == cur {
		delete(r.uidRoom, s.UID())
	}
	serverID := sessionString(s, SessionInstServerID)
	pending := sessionLeavePending(s)
	clearSessionInstanceBind(s)
	clearSessionLeavePending(s, cur)
	if err := r.pushUnbind(ctx, s, cur); err != nil {
		_ = s.Set(SessionInstRoomID, cur)
		_ = s.Set(SessionInstServerID, serverID)
		_ = setSessionLeavePending(s, pending)
		return err
	}
	return nil
}

func (r *Room) lookupServerID(ctx context.Context, roomID string) (string, bool, error) {
	if r.owned.has(roomID) {
		return r.app.GetServerID(), true, nil
	}
	if r.loc == nil {
		return "", false, nil
	}
	return r.loc.Lookup(ctx, roomID)
}

// Create 在本进程创建实例房，创建者自动入房并成为房主。
// 创建成功后写入 roomId → serverId 目录，供按 roomId 查找。若上一次失败回滚留下的补退标记已指向不再加入的旧房，则清掉；仍是 leftover 成员时保留该标记。
// PutOwned 报错、入组失败，或入组后 GroupMembers 失败时：先解开创建者绑定，再删目录键。
// 删除失败则本进程继续持有该房，不得先丢掉 registry。创建者随后断开只会退组成员，不会删空房（供他人 enter）。
// 失败回滚若退组也失败，仍把该房加入会话补退列表供断线补退。
// 会话状态推送到 connector 失败时同样回滚并返回错误。
func (r *Room) Create(ctx context.Context, _ *CreateReq) (*CreateResponse, error) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &CreateResponse{Code: code, Result: msg}, nil
	}

	r.instMu.Lock()
	defer r.instMu.Unlock()

	uid := s.UID()
	if err := r.forgetIfLeft(ctx, s); err != nil {
		return nil, err
	}
	r.clearStaleUID(ctx, uid)
	if cur := sessionInstRoomID(s); cur != "" {
		return &CreateResponse{Code: 409, Result: "already in a room"}, nil
	}
	if rid, ok := r.uidRoom[uid]; ok && rid != "" {
		return &CreateResponse{Code: 409, Result: "already in a room"}, nil
	}

	if r.owned.len() >= r.maxRoomsPerProcess() {
		r.reclaimEmptyOwned(ctx)
	}

	roomID := uuid.NewString()
	group := InstanceGroup(roomID)

	serverID := r.app.GetServerID()
	if err := r.indexInstanceGroup(ctx, roomID, serverID); err != nil {
		return nil, err
	}
	if err := r.app.GroupCreate(ctx, group); err != nil {
		return nil, err
	}
	if !r.owned.tryPut(roomID, uid, r.maxRoomsPerProcess()) {
		r.dropInstanceGroup(ctx, "create capacity", roomID, group)
		return &CreateResponse{Code: 503, Result: "room capacity reached"}, nil
	}
	if r.loc != nil {
		if err := r.loc.PutOwned(ctx, roomID, serverID, uid); err != nil {
			r.rollbackCreatedRoom(ctx, roomID, group)
			return nil, err
		}
	}
	if err := r.app.GroupAddMember(ctx, group, uid); err != nil {
		r.rollbackCreatedRoom(ctx, roomID, group)
		return nil, err
	}
	r.uidRoom[uid] = roomID
	_ = s.Set(SessionInstRoomID, roomID)
	_ = s.Set(SessionInstServerID, serverID)
	fail := func(err error) (*CreateResponse, error) {
		err = withRollbackErr(err, r.unbindInstanceMember(ctx, s, uid, roomID, group))
		r.rollbackCreatedRoom(ctx, roomID, group)
		return nil, err
	}
	if err := pushSession(ctx, s); err != nil {
		return fail(err)
	}
	if err := s.OnClose(func() {
		leaveGroupOnClose(r.app, group, uid)
	}); err != nil {
		_ = err
	}

	members, err := r.app.GroupMembers(ctx, group)
	if err != nil {
		return fail(err)
	}
	if err := r.reconcileLeaveMarkerAfterSuccessfulBind(ctx, s); err != nil {
		return fail(err)
	}
	_ = s.Push("onMembers", &AllMembers{Members: members})
	return &CreateResponse{
		Code:     200,
		Result:   "success",
		RoomID:   roomID,
		ServerID: serverID,
	}, nil
}

// Lookup 按 roomId 返回 owner serverId。本进程持有该房，或目录能解析到 owner 时成功。
// 客户端可只拿 roomId 进房；带回的 serverId 须与目录 owner 一致。
func (r *Room) Lookup(ctx context.Context, req *LookupReq) (*LookupResponse, error) {
	if _, err := sessionx.RequireSession(ctx); err != nil {
		code, msg := sessionx.AuthReject(err)
		return &LookupResponse{Code: code, Result: msg}, nil
	}
	roomID := ""
	if req != nil {
		roomID = strings.TrimSpace(req.RoomID)
	}
	if roomID == "" {
		return &LookupResponse{Code: 400, Result: "roomId required"}, nil
	}
	r.instMu.Lock()
	r.ensureOwned(ctx, roomID)
	r.instMu.Unlock()
	sid, found, err := r.lookupServerID(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if !found || sid == "" {
		return &LookupResponse{Code: 404, Result: "room not found"}, nil
	}
	return &LookupResponse{
		Code:     200,
		Result:   "success",
		RoomID:   roomID,
		ServerID: sid,
	}, nil
}

// Enter 加入已有实例房。带 serverId 且与本进程不符时 404；不带 serverId 时本进程须持有该 roomId。
// 进房成功后：补退标记指向刚进入的同一间房，或玩家已不在标记旧房时清掉；仍是旧房 leftover 成员时保留，以便断线补退。当前房绑定仍留给断线退组。
// 调用者已在组内时（GroupAddMember 返回 ErrMemberAlreadyExists）按已入组继续绑定，便于失败回滚后的 leftover 成员重进。
// 绑定后若 GroupMembers 失败：调用前会话未绑在该房的加入者（含 leftover 成员）解开绑定并尽量退组，失败响应不得留下未成功返回的进房绑定。
// 调用前已绑在该房且仍在组内的成员保留原绑定。
// 只回滚该加入者；房间与既有成员保持。退组失败时也不丢掉 registry，lookup 仍须对准本进程持有的房间。
// 失败回滚若退组也失败，仍把该房加入会话补退列表供断线补退。
// 成功进房后取消该玩家在本房的后台补退。leftover 成员不计入人数上限，也不接收本房广播。
// 会话状态推送到 connector 失败时按同样规则回滚并返回错误。
func (r *Room) Enter(ctx context.Context, req *EnterReq) (*JoinResponse, error) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &JoinResponse{Code: code, Result: msg}, nil
	}
	roomID := strings.TrimSpace(req.RoomID)
	if roomID == "" {
		return &JoinResponse{Code: 400, Result: "roomId required"}, nil
	}
	if r.serverMismatch(req.ServerID) {
		return &JoinResponse{Code: 404, Result: "serverId mismatch"}, nil
	}

	r.instMu.Lock()
	defer r.instMu.Unlock()

	uid := s.UID()
	if err := r.forgetIfLeft(ctx, s); err != nil {
		return nil, err
	}
	r.clearStaleUID(ctx, uid)
	if cur := sessionInstRoomID(s); cur != "" && cur != roomID {
		return &JoinResponse{Code: 409, Result: "already in a room"}, nil
	}
	if rid, ok := r.uidRoom[uid]; ok && rid != "" && rid != roomID {
		return &JoinResponse{Code: 409, Result: "already in a room"}, nil
	}
	r.ensureOwned(ctx, roomID)
	if !r.owned.has(roomID) {
		return &JoinResponse{Code: 404, Result: "room not on this server"}, nil
	}

	group := InstanceGroup(roomID)
	members, err := r.app.GroupMembers(ctx, group)
	if err != nil {
		return nil, err
	}
	already := false
	for _, m := range members {
		if m == uid {
			already = true
			break
		}
	}
	// leftover 成员不占人数；leftover 成员自己重新进房时也要检查上限。
	leftover := r.owned.isLeftover(roomID, uid)
	if (!already || leftover) && len(r.activeInstanceMembers(roomID, members)) >= r.maxInstanceMembers() {
		return &JoinResponse{Code: 403, Result: "room full"}, nil
	}
	wasBound := sessionInstRoomID(s) == roomID && !r.owned.isRevoked(roomID, uid) && !leftover
	if err := r.app.GroupAddMember(ctx, group, uid); err != nil {
		if !errors.Is(err, constants.ErrMemberAlreadyExists) {
			return nil, err
		}
		already = true
	}
	reentry := already && wasBound
	r.uidRoom[uid] = roomID
	serverID := r.app.GetServerID()
	_ = s.Set(SessionInstRoomID, roomID)
	_ = s.Set(SessionInstServerID, serverID)
	// 只有调用前已绑在该房的成员保留绑定；leftover 成员不得仅凭组内关系获得本次新写入的绑定。
	fail := func(err error) (*JoinResponse, error) {
		if !reentry {
			err = withRollbackErr(err, r.unbindInstanceMember(ctx, s, uid, roomID, group))
		}
		return nil, err
	}
	if err := pushSession(ctx, s); err != nil {
		return fail(err)
	}

	// 已绑定成员重复进房不再追加断线回调；leftover 成员重新绑定时仍按新进房处理。
	if !reentry {
		if err := s.OnClose(func() {
			leaveGroupOnClose(r.app, group, uid)
		}); err != nil {
			_ = err
		}
	}

	members, err = r.app.GroupMembers(ctx, group)
	if err != nil {
		return fail(err)
	}
	if err := r.reconcileLeaveMarkerAfterSuccessfulBind(ctx, s); err != nil {
		return fail(err)
	}
	if err := r.restoreBind(ctx, roomID, uid); err != nil {
		return fail(err)
	}
	r.owned.dropLeftover(roomID, uid)
	r.owned.markKickTargetReentered(roomID, uid)
	_ = s.Push("onMembers", &AllMembers{Members: r.activeInstanceMembers(roomID, members)})
	if !reentry {
		_ = r.broadcastInstance(ctx, roomID, members, "onNewUser", &NewUser{
			Content: fmt.Sprintf("New user: %s", uid),
		})
	}
	return &JoinResponse{Code: 200, Result: "success"}, nil
}

// Exit 离开实例房；须会话当前房绑定对准该 roomId，且调用者仍在组内。
// 失败的 Create/Enter 会解开绑定；退组失败时玩家可能仍留在 Group 里，不得仅凭成员关系或已知 roomId 离开，也不得因此回收空房。
// 省略 roomId 时用会话当前实例房。仅当退出的是会话当前房时清 session。
// GroupRemoveMember 失败时不得解开绑定或报成功，以便重试 exit 或断线钩子仍能按会话 roomId 退组。
// 解绑推送到 connector 失败时返回错误并暂不回收空房，重试 exit 完成清理。
// 只有真实退组后留下的撤销记录才允许重试时回收空房；失败进房等其他撤销记录不会触发回收。
// 显式 exit 且空房时才回收 Group / registry / 目录。owner 进程重启后 uidRoom 不重建，仍绑在该房且仍在组内的会话可以继续 exit。
func (r *Room) Exit(ctx context.Context, req *ExitReq) (*JoinResponse, error) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &JoinResponse{Code: code, Result: msg}, nil
	}
	if req == nil {
		return &JoinResponse{Code: 400, Result: "roomId required"}, nil
	}
	if r.serverMismatch(req.ServerID) {
		return &JoinResponse{Code: 404, Result: "serverId mismatch"}, nil
	}
	cur := sessionInstRoomID(s)
	roomID := strings.TrimSpace(req.RoomID)
	if roomID == "" {
		roomID = cur
	}
	if roomID == "" {
		return &JoinResponse{Code: 400, Result: "roomId required"}, nil
	}
	if sessionInstRoomID(s) != roomID {
		return &JoinResponse{Code: 403, Result: "not in room"}, nil
	}

	r.instMu.Lock()
	defer r.instMu.Unlock()

	r.ensureOwned(ctx, roomID)
	if !r.owned.has(roomID) {
		return &JoinResponse{Code: 404, Result: "room not on this server"}, nil
	}
	uid := s.UID()
	group := InstanceGroup(roomID)
	in, err := r.app.GroupContainsMember(ctx, group, uid)
	if err != nil {
		return nil, err
	}
	revoked := r.owned.isRevoked(roomID, uid)
	pendingExit := r.owned.isPendingExit(roomID, uid)
	if !in {
		// 已不在组内：若 session 仍记着本房，清掉陈旧标记（幂等 exit），避免永久 409。
		if cur == roomID {
			if r.uidRoom[uid] == roomID {
				delete(r.uidRoom, uid)
			}
			clearSessionInstanceBind(s)
			clearSessionLeavePending(s, roomID)
			if err := r.pushUnbind(ctx, s, roomID); err != nil {
				return nil, err
			}
			if pendingExit {
				r.reclaimIfEmpty(ctx, roomID)
			}
			return &JoinResponse{Code: 200, Result: "success"}, nil
		}
		return &JoinResponse{Code: 403, Result: "not in room"}, nil
	}
	if revoked {
		return &JoinResponse{Code: 403, Result: "not in room"}, nil
	}
	if err := r.app.GroupRemoveMember(ctx, group, uid); err != nil {
		return nil, err
	}
	r.owned.dropLeftover(roomID, uid)
	if r.uidRoom[uid] == roomID {
		delete(r.uidRoom, uid)
	}
	if cur == roomID {
		clearSessionInstanceBind(s)
		clearSessionLeavePending(s, roomID)
		if err := r.pushUnbindAs(ctx, s, roomID, true); err != nil {
			return nil, err
		}
	}
	r.reclaimIfEmpty(ctx, roomID)
	return &JoinResponse{Code: 200, Result: "success"}, nil
}

// Kick 房主将成员移出实例房。须会话当前房绑定对准该 roomId，且调用者仍是房主并在组内。
// 失败的 Create/Enter 会解开绑定；退组失败且目录删除失败时，创建者可能仍是目录房主并留在 Group 里，不得仅凭房主 uid 或成员关系踢人。
// 被踢者离开 Group，之后 say 不会再广播。成功 kick 后须清掉目标 SessionInstRoomID：单体改本进程 frontend 会话；集群绑定在 connector，走内部 RPC。清绑定失败不得报成功。
// GroupRemoveMember 失败时不得报成功、不得清 uidRoom、不得解开目标绑定、不得推 onKicked，以便房主重试；目标会话仍绑在该房，断线仍可按会话 roomId 退组。
// 成功退组后若清目标绑定或 GroupMembers 失败，向房主返回该错误（成员已离开），并在 owner 内存记下这次半完成的 kick。
// 房主重试同一 kick 时继续未完成的步骤；从未在组内的玩家仍返回 404。
// 每间房最多保留人数上限条半完成记录，超出时淘汰最早的一条，被淘汰的目标重试返回 404。
// onKicked 只在清绑定和取成员列表都成功后推送一次。
// 目标在半完成期间成功重新进房时，旧进度作废：目标仍在组内则重试返回 409 并保留新绑定，再次 kick 才按新的踢人处理。
// 空房回收与人数上限不变：踢人后若仍有成员则保留房间。owner 进程重启后 uidRoom 不重建，仍绑在该房的房主可以继续 kick。
func (r *Room) Kick(ctx context.Context, req *KickReq) (*JoinResponse, error) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &JoinResponse{Code: code, Result: msg}, nil
	}
	if req == nil {
		return &JoinResponse{Code: 400, Result: "roomId required"}, nil
	}
	if r.serverMismatch(req.ServerID) {
		return &JoinResponse{Code: 404, Result: "serverId mismatch"}, nil
	}
	roomID := strings.TrimSpace(req.RoomID)
	if roomID == "" {
		roomID = sessionInstRoomID(s)
	}
	target := strings.TrimSpace(req.UID)
	if roomID == "" {
		return &JoinResponse{Code: 400, Result: "roomId required"}, nil
	}
	if target == "" {
		return &JoinResponse{Code: 400, Result: "uid required"}, nil
	}
	if sessionInstRoomID(s) != roomID {
		return &JoinResponse{Code: 403, Result: "not in room"}, nil
	}

	r.instMu.Lock()
	defer r.instMu.Unlock()

	r.ensureOwned(ctx, roomID)
	if !r.owned.has(roomID) {
		return &JoinResponse{Code: 404, Result: "room not on this server"}, nil
	}
	caller := s.UID()
	if r.owned.isRevoked(roomID, caller) {
		return &JoinResponse{Code: 403, Result: "not in room"}, nil
	}
	if r.owned.owner(roomID) != caller {
		return &JoinResponse{Code: 403, Result: "not room owner"}, nil
	}
	if target == caller {
		return &JoinResponse{Code: 400, Result: "cannot kick self"}, nil
	}

	group := InstanceGroup(roomID)
	inRoom, err := r.app.GroupContainsMember(ctx, group, caller)
	if err != nil {
		return nil, err
	}
	if !inRoom {
		return &JoinResponse{Code: 403, Result: "not in room"}, nil
	}
	inTarget, err := r.app.GroupContainsMember(ctx, group, target)
	if err != nil {
		return nil, err
	}
	pending, retry := r.owned.pendingKick(roomID, target)
	if retry && pending.reentered {
		r.owned.dropPendingKick(roomID, target)
		retry = false
		if inTarget && !r.owned.isLeftover(roomID, target) {
			return &JoinResponse{Code: 409, Result: "member re-entered room"}, nil
		}
	}
	if !inTarget && !retry {
		return &JoinResponse{Code: 404, Result: "member not in room"}, nil
	}

	if inTarget {
		if err := r.app.GroupRemoveMember(ctx, group, target); err != nil {
			return nil, err
		}
		r.owned.dropLeftover(roomID, target)
		if r.uidRoom[target] == roomID {
			delete(r.uidRoom, target)
		}
		pending = r.owned.startPendingKick(roomID, target, r.maxInstanceMembers())
	}
	if !pending.bindCleared {
		if err := r.clearKickedTargetBind(ctx, target, roomID); err != nil {
			return nil, err
		}
		r.owned.markPendingKickBindCleared(roomID, target)
	}
	members, err := r.app.GroupMembers(ctx, group)
	if err != nil {
		return nil, err
	}
	r.owned.dropPendingKick(roomID, target)
	_, _ = r.app.SendPushToUsers("onKicked", &KickedPush{RoomID: roomID, UID: target}, []string{target}, r.frontendType)
	_ = r.broadcastInstance(ctx, roomID, members, "onMembers", &AllMembers{Members: r.activeInstanceMembers(roomID, members)})
	_ = r.broadcastInstance(ctx, roomID, members, "onKicked", &KickedPush{RoomID: roomID, UID: target})
	return &JoinResponse{Code: 200, Result: "success"}, nil
}

// Say 实例房聊天（仅 owner 进程）。须会话当前房绑定对准该 roomId，且调用者仍在组内。
// 失败的 Create/Enter 会解开绑定；退组失败时玩家可能仍留在 Group 里，不得仅凭成员关系或已知 roomId 继续发言。
// 被踢后 Group 不含该 uid，发言被丢弃。owner 进程重启后 uidRoom 不重建，仍绑在该房且仍在组内的会话可以继续 say。
func (r *Room) Say(ctx context.Context, req *SayReq) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		return
	}
	if !r.allowChat(s, "room.say") {
		return
	}
	if req == nil || r.serverMismatch(req.ServerID) {
		return
	}
	roomID := strings.TrimSpace(req.RoomID)
	if roomID == "" {
		return
	}
	if sessionInstRoomID(s) != roomID {
		return
	}
	r.instMu.Lock()
	r.ensureOwned(ctx, roomID)
	uid := s.UID()
	owned := r.owned.has(roomID) && !r.owned.isRevoked(roomID, uid)
	r.instMu.Unlock()
	if !owned {
		return
	}
	group := InstanceGroup(roomID)
	ok, err := r.app.GroupContainsMember(ctx, group, uid)
	if err != nil || !ok {
		return
	}
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return
	}
	if utf8.RuneCountInString(content) > r.maxChatLen() {
		return
	}
	name := uid
	if v := s.Get("username"); v != nil {
		if uname, ok := v.(string); ok && strings.TrimSpace(uname) != "" {
			name = strings.TrimSpace(uname)
		}
	}
	r.broadcastSay(ctx, roomID, &UserMessage{
		Name:    name,
		Content: content,
	})
}
