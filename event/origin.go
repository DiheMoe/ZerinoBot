package event

import "cmp"

// Chat 表示一个群或单聊目标，GroupOpenID 非空时为群聊，否则为 UserOpenID 单聊。
type Chat struct {
	GroupOpenID string
	UserOpenID  string
}

// Origin 表示事件所属的群或单聊及关联的群成员。
type Origin struct {
	Chat
	MemberOpenID string
}

// OriginOf 提取事件的来源，缺少必要 openid 或未知事件类型时返回零值和 false。
func OriginOf(ev Event) (Origin, bool) {
	switch e := ev.(type) {
	case *GroupAtMessage:
		return inGroup(e.GroupOpenID, e.Author.MemberOpenID)
	case *GroupMessage:
		return inGroup(e.GroupOpenID, e.Author.MemberOpenID)
	case *C2CMessage:
		return withUser(e.Author.UserOpenID)
	case *Interaction:
		switch e.Scene {
		case SceneGroup:
			// 群服务设置交互（type 20）只带 group_openid 而没有 group_member_openid，来源是整个群。
			if e.GroupMemberOpenID == "" {
				return wholeGroup(e.GroupOpenID)
			}
			return inGroup(e.GroupOpenID, e.GroupMemberOpenID)
		case SceneC2C:
			return withUser(e.UserOpenID)
		}
	case *GroupAddRobot:
		return wholeGroup(e.GroupOpenID)
	case *GroupDelRobot:
		return wholeGroup(e.GroupOpenID)
	case *GroupMsgReject:
		return wholeGroup(e.GroupOpenID)
	case *GroupMsgReceive:
		return wholeGroup(e.GroupOpenID)
	case *GroupMemberAdd:
		return inGroup(e.GroupOpenID, e.MemberOpenID)
	case *GroupMemberRemove:
		return inGroup(e.GroupOpenID, e.MemberOpenID)
	case *GroupJoinRequest:
		return inGroup(e.GroupOpenID, e.MemberOpenID)
	case *FriendAdd:
		return withUser(e.UserOpenID)
	case *FriendDel:
		return withUser(e.UserOpenID)
	case *C2CMsgReject:
		return withUser(e.UserOpenID)
	case *C2CMsgReceive:
		return withUser(e.UserOpenID)
	}
	return Origin{}, false
}

// SenderOf 返回发出消息或触发交互的用户的 openid（群里是成员的 member_openid，单聊是 user_openid），其余事件返回空字符串。
// 成员退群这类通知的 Origin 虽然带着成员，但这个成员是通知所说的人，不是向机器人发出消息或交互的人，所以通知没有发送者。
func SenderOf(ev Event) string {
	switch ev.(type) {
	case *GroupAtMessage, *GroupMessage, *C2CMessage, *Interaction:
		origin, _ := OriginOf(ev)
		return cmp.Or(origin.MemberOpenID, origin.UserOpenID)
	}
	return ""
}

func inGroup(group, member string) (Origin, bool) {
	if group == "" || member == "" {
		return Origin{}, false
	}
	return Origin{Chat: Chat{GroupOpenID: group}, MemberOpenID: member}, true
}

func wholeGroup(group string) (Origin, bool) {
	if group == "" {
		return Origin{}, false
	}
	return Origin{Chat: Chat{GroupOpenID: group}}, true
}

func withUser(user string) (Origin, bool) {
	if user == "" {
		return Origin{}, false
	}
	return Origin{Chat: Chat{UserOpenID: user}}, true
}
