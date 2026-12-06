package event

import (
	"encoding/json"
	"errors"
	"fmt"
)

var errNotDispatch = errors.New("event: payload is not a dispatch")

var constructors = map[string]func() Event{
	TypeGroupAtMessage:    func() Event { return new(GroupAtMessage) },
	TypeGroupMessage:      func() Event { return new(GroupMessage) },
	TypeC2CMessage:        func() Event { return new(C2CMessage) },
	TypeInteraction:       func() Event { return new(Interaction) },
	TypeGroupAddRobot:     func() Event { return new(GroupAddRobot) },
	TypeGroupDelRobot:     func() Event { return new(GroupDelRobot) },
	TypeGroupMsgReject:    func() Event { return new(GroupMsgReject) },
	TypeGroupMsgReceive:   func() Event { return new(GroupMsgReceive) },
	TypeGroupMemberAdd:    func() Event { return new(GroupMemberAdd) },
	TypeGroupMemberRemove: func() Event { return new(GroupMemberRemove) },
	TypeGroupJoinRequest:  func() Event { return new(GroupJoinRequest) },
	TypeFriendAdd:         func() Event { return new(FriendAdd) },
	TypeFriendDel:         func() Event { return new(FriendDel) },
	TypeC2CMsgReject:      func() Event { return new(C2CMsgReject) },
	TypeC2CMsgReceive:     func() Event { return new(C2CMsgReceive) },
}

// Decode 将 p 解码为具体事件类型，未知事件类型返回 [Unknown]。
// p.Op 非 [OpDispatch]、缺少事件类型或 JSON 结构不匹配时返回错误。
func Decode(p *Payload) (Event, error) {
	if p.Op != OpDispatch {
		return nil, fmt.Errorf("event: decode op %d: %w", p.Op, errNotDispatch)
	}
	if p.Type == "" {
		return nil, errors.New("event: dispatch has no event type")
	}
	newEvent, ok := constructors[p.Type]
	if !ok {
		return &Unknown{Meta: Meta{EventID: p.ID}, EventType: p.Type, Raw: p.Data}, nil
	}
	e := newEvent()
	if err := json.Unmarshal(p.Data, e); err != nil {
		return nil, fmt.Errorf("event: decode %s: %w", p.Type, err)
	}
	e.setEventID(p.ID)
	return e, nil
}
