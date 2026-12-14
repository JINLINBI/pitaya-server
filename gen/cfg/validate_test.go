package cfg

import "testing"

func TestGlobalConfigValidate(t *testing.T) {
	ok := &GlobalConfig{
		MinUsernameLen: 3, MaxUsernameLen: 32, MaxFriends: 10,
		MaxMailboxTitleLen: 8, MaxMailboxBodyLen: 16, MaxMailboxMessages: 5,
		DefaultListLimit: 20, MaxLobbyMembers: 50, MaxChatMessageLen: 100,
	}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := *ok
	bad.MinUsernameLen = 40
	if err := bad.Validate(); err == nil {
		t.Fatal("expected min>max error")
	}
	bad2 := *ok
	bad2.MaxFriends = 0
	if err := bad2.Validate(); err == nil {
		t.Fatal("expected max_friends error")
	}
}
