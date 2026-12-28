package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/topfreegames/pitaya/v3/pkg/client"
	"github.com/topfreegames/pitaya/v3/pkg/conn/message"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:3250", "connector address host:port")
	user := flag.String("user", "", "login username")
	pass := flag.String("password", "", "login password (required unless demo login)")
	register := flag.Bool("register", false, "register account before login")
	cluster := flag.Bool("cluster", false, "use 3-part routes (serverType.service.method) for cluster backends")
	sendMsg := flag.String("send", "", "send one lobby chat message then exit (non-interactive)")
	expectPush := flag.String("expect-push", "", "wait for onMessage containing this substring then exit")
	timeoutSec := flag.Int("timeout", 15, "seconds for --expect-push / --send wait")
	skipLobby := flag.Bool("skip-lobby", false, "do not auto room.join lobby")
	createRoom := flag.Bool("create-room", false, "create instance room; print room_id=/server_id= then exit (implies --skip-lobby)")
	enterRoom := flag.String("enter-room", "", "instance roomId to enter (--room-server optional; omit to lookup by roomId)")
	roomServer := flag.String("room-server", "", "optional instance serverId sent with --enter-room; must match the directory owner (routing always follows roomId)")
	reenterRoom := flag.Bool("reenter-room", false, "send room.enter again on the same session after entering (needs --create-room or --enter-room)")
	sayMsg := flag.String("say", "", "send one instance-room message then exit (needs --enter-room)")
	kickUID := flag.String("kick", "", "room owner kicks this uid then exit (needs --enter-room)")
	expectKick := flag.Bool("expect-kick", false, "wait for onKicked, check the session is unbound from the room, then exit (needs --enter-room)")
	flag.Parse()

	username := strings.TrimSpace(*user)
	password := strings.TrimSpace(*pass)
	if username == "" {
		fmt.Fprintln(os.Stderr, "usage: client --addr host:port --user name [--password pass] [--register] [--cluster] [--send msg] [--expect-push substr] [--create-room|--enter-room id [--room-server sid] [--reenter-room] [--say msg] [--kick uid]]")
		os.Exit(2)
	}

	wantCreate := *createRoom
	wantEnter := strings.TrimSpace(*enterRoom)
	wantServer := strings.TrimSpace(*roomServer)
	wantSay := strings.TrimSpace(*sayMsg)
	wantKick := strings.TrimSpace(*kickUID)
	if wantSay != "" && wantEnter == "" {
		fmt.Fprintln(os.Stderr, "--say requires --enter-room")
		os.Exit(2)
	}
	if wantKick != "" && wantEnter == "" {
		fmt.Fprintln(os.Stderr, "--kick requires --enter-room")
		os.Exit(2)
	}
	if *expectKick && wantEnter == "" {
		fmt.Fprintln(os.Stderr, "--expect-kick requires --enter-room")
		os.Exit(2)
	}
	if *reenterRoom && !wantCreate && wantEnter == "" {
		fmt.Fprintln(os.Stderr, "--reenter-room requires --create-room or --enter-room")
		os.Exit(2)
	}
	if wantCreate {
		*skipLobby = true
	}
	if wantEnter != "" {
		*skipLobby = true
	}

	rt := newRouter(*cluster)

	c := client.New(logrus.ErrorLevel, 10*time.Second)
	if err := c.ConnectTo(*addr); err != nil {
		fmt.Fprintf(os.Stderr, "connect %s: %v\n", *addr, err)
		os.Exit(1)
	}
	defer c.Disconnect()

	if *register {
		regBody, _ := json.Marshal(map[string]string{"username": username, "password": passwordOrDefault(password)})
		if err := request(c, rt("account.register"), regBody); err != nil {
			fmt.Fprintf(os.Stderr, "register: %v\n", err)
			os.Exit(1)
		}
	}

	if password != "" {
		loginBody, _ := json.Marshal(map[string]string{"username": username, "password": password})
		token, err := loginAndGetToken(c, rt, loginBody)
		if err != nil {
			fmt.Fprintf(os.Stderr, "login: %v\n", err)
			os.Exit(1)
		}
		bindBody, _ := json.Marshal(map[string]string{"token": token})
		if err := request(c, rt("connector.bind"), bindBody); err != nil {
			fmt.Fprintf(os.Stderr, "bind: %v\n", err)
			os.Exit(1)
		}
	} else {
		loginBody, _ := json.Marshal(map[string]string{"username": username})
		if err := request(c, rt("connector.login"), loginBody); err != nil {
			fmt.Fprintf(os.Stderr, "login (demo): %v\n", err)
			os.Exit(1)
		}
	}

	if wantCreate {
		roomID, serverID, err := createInstanceRoom(c, rt)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create-room: %v\n", err)
			os.Exit(1)
		}
		if *reenterRoom {
			reenterInstanceRoom(c, rt, roomID, serverID)
		}
		fmt.Printf("logged in as %s via %s (cluster=%v)\n", username, *addr, *cluster)
		fmt.Printf("room_id=%s\nserver_id=%s\n", roomID, serverID)
		return
	}

	if wantEnter != "" {
		body, _ := json.Marshal(instancePayload(wantEnter, wantServer, "", ""))
		if err := request(c, rt("room.enter"), body); err != nil {
			fmt.Fprintf(os.Stderr, "enter: %v\n", err)
			os.Exit(1)
		}
		if *reenterRoom {
			reenterInstanceRoom(c, rt, wantEnter, wantServer)
		}
	} else if !*skipLobby {
		if err := request(c, rt("room.join"), nil); err != nil {
			fmt.Fprintf(os.Stderr, "join: %v\n", err)
			os.Exit(1)
		}
	}

	fmt.Printf("logged in as %s via %s (cluster=%v)\n", username, *addr, *cluster)

	expect := strings.TrimSpace(*expectPush)
	send := strings.TrimSpace(*sendMsg)
	timeout := time.Duration(*timeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 15 * time.Second
	}

	if *expectKick {
		if err := expectKickUnbound(c, rt, wantEnter, timeout); err != nil {
			fmt.Fprintf(os.Stderr, "expect-kick: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("kicked and unbound from %s\n", wantEnter)
		return
	}

	if expect != "" {
		if err := waitForPush(c, expect, timeout); err != nil {
			fmt.Fprintf(os.Stderr, "expect-push: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("got expected push containing %q\n", expect)
		return
	}

	if wantSay != "" {
		body, _ := json.Marshal(instancePayload(wantEnter, wantServer, wantSay, ""))
		if err := c.SendNotify(rt("room.say"), body); err != nil {
			fmt.Fprintf(os.Stderr, "say: %v\n", err)
			os.Exit(1)
		}
		time.Sleep(500 * time.Millisecond)
		fmt.Printf("said %q\n", wantSay)
		return
	}

	if wantKick != "" {
		body, _ := json.Marshal(instancePayload(wantEnter, wantServer, "", wantKick))
		if err := request(c, rt("room.kick"), body); err != nil {
			fmt.Fprintf(os.Stderr, "kick: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("kicked %s\n", wantKick)
		return
	}

	if send != "" {
		body, _ := json.Marshal(map[string]string{"content": send})
		if err := c.SendNotify(rt("room.message"), body); err != nil {
			fmt.Fprintf(os.Stderr, "send: %v\n", err)
			os.Exit(1)
		}
		// 给 NATS push 一点时间发出；非交互模式随即退出。
		time.Sleep(500 * time.Millisecond)
		fmt.Printf("sent %q\n", send)
		return
	}

	go drainPushes(c)

	if wantEnter != "" {
		fmt.Println("type a message and press Enter (instance say); Ctrl+D to quit")
	} else {
		fmt.Println("type a message and press Enter; Ctrl+D to quit")
	}

	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			continue
		}
		if wantEnter != "" {
			body, _ := json.Marshal(instancePayload(wantEnter, wantServer, text, ""))
			if err := c.SendNotify(rt("room.say"), body); err != nil {
				fmt.Fprintf(os.Stderr, "say: %v\n", err)
			}
			continue
		}
		body, _ := json.Marshal(map[string]string{"content": text})
		if err := c.SendNotify(rt("room.message"), body); err != nil {
			fmt.Fprintf(os.Stderr, "send: %v\n", err)
		}
	}
}

func instancePayload(roomID, serverID, content, kickUID string) map[string]string {
	body := map[string]string{"roomId": roomID}
	if serverID != "" {
		body["serverId"] = serverID
	}
	if content != "" {
		body["content"] = content
	}
	if kickUID != "" {
		body["uid"] = kickUID
	}
	return body
}

// reenterInstanceRoom 在同一会话上再次进入当前实例房，验证重复 enter 幂等成功。
func reenterInstanceRoom(c *client.Client, rt func(string) string, roomID, serverID string) {
	body, _ := json.Marshal(instancePayload(roomID, serverID, "", ""))
	if err := request(c, rt("room.enter"), body); err != nil {
		fmt.Fprintf(os.Stderr, "reenter: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("reentered %s on the same session\n", roomID)
}

func createInstanceRoom(c *client.Client, rt func(string) string) (roomID, serverID string, err error) {
	route := rt("room.create")
	id, err := c.SendRequest(route, []byte("{}"))
	if err != nil {
		return "", "", err
	}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-deadline:
			return "", "", fmt.Errorf("timeout waiting for %s", route)
		case msg := <-c.MsgChannel():
			if msg == nil {
				continue
			}
			if msg.Type == message.Response && msg.ID == id {
				if msg.Err {
					return "", "", fmt.Errorf("%s: %s", route, string(msg.Data))
				}
				if err := checkResponseCode(route, msg.Data); err != nil {
					return "", "", err
				}
				var resp struct {
					Code     int    `json:"code"`
					Result   string `json:"result"`
					RoomID   string `json:"roomId"`
					ServerID string `json:"serverId"`
				}
				if err := json.Unmarshal(msg.Data, &resp); err != nil {
					return "", "", err
				}
				fmt.Printf("< %s %s\n", route, string(msg.Data))
				if resp.RoomID == "" || resp.ServerID == "" {
					return "", "", fmt.Errorf("%s: missing roomId/serverId", route)
				}
				return resp.RoomID, resp.ServerID, nil
			}
			printPush(msg)
		}
	}
}

// expectKickUnbound 等待本房的 onKicked，再确认会话已不再绑定该房。
// room.exit 对仍绑定该房但已退组的会话返回 200，只有绑定已清掉时才返回 not in room。
// room.create / room.enter 会顺带清掉陈旧绑定，不能用来判断 kick 是否已解绑。
func expectKickUnbound(c *client.Client, rt func(string) string, roomID string, timeout time.Duration) error {
	deadline := time.After(timeout)
wait:
	for {
		select {
		case <-deadline:
			return fmt.Errorf("timeout waiting for onKicked from %s", roomID)
		case msg := <-c.MsgChannel():
			if msg == nil {
				continue
			}
			printPush(msg)
			if msg.Route != "onKicked" {
				continue
			}
			var k struct {
				RoomID string `json:"roomId"`
			}
			if err := json.Unmarshal(msg.Data, &k); err == nil && k.RoomID == roomID {
				break wait
			}
		}
	}
	route := rt("room.exit")
	body, _ := json.Marshal(instancePayload(roomID, "", "", ""))
	err := request(c, route, body)
	if err == nil {
		return fmt.Errorf("%s succeeded: session still bound to %s", route, roomID)
	}
	if err.Error() != route+": not in room" {
		return err
	}
	return nil
}

// waitForPush 等待 onMessage 内容包含 want（用于跨 connector / 双 room 烟雾）。
func waitForPush(c *client.Client, want string, timeout time.Duration) error {
	deadline := time.After(timeout)
	for {
		select {
		case <-deadline:
			return fmt.Errorf("timeout waiting for onMessage containing %q", want)
		case msg := <-c.MsgChannel():
			if msg == nil {
				continue
			}
			if msg.Type == message.Push || msg.Type == message.Notify {
				if msg.Route == "onMessage" {
					var m struct {
						Name    string `json:"name"`
						Content string `json:"content"`
					}
					_ = json.Unmarshal(msg.Data, &m)
					fmt.Printf("[%s] %s\n", m.Name, m.Content)
					if strings.Contains(m.Content, want) || strings.Contains(string(msg.Data), want) {
						return nil
					}
					continue
				}
				printPush(msg)
			}
		}
	}
}

// independentServices 挂在独立 --type 上的服务：{短路由前缀, backend type}。
// 默认空；make new-service --type 会追加。
var independentServices = [][]string{
	// scaffold:independent-services:begin
	// scaffold:independent-services:end
}

// newRouter 将短路由映射为集群三元组：serverType.service.method。
// 单体（Standalone，server type=connector）用两段短路由即可。
func newRouter(cluster bool) func(string) string {
	if !cluster {
		return func(short string) string { return short }
	}
	// 业务挂在哪个 --type 进程上，就以该 type 为 SvType。
	// accountColocated：与 account 同进程的短路由前缀（脚手架默认追加）。
	accountColocated := []string{
		// scaffold:account-services:begin
		"mailbox",
		"friends",
		"inventory",
		"shop",
		"roominvite",
		"party",
		// scaffold:account-services:end
	}
	prefix := map[string]string{
		"account.":   "account.",
		"room.":      "room.",
		"connector.": "", // frontend 本地，保持两段
	}
	for _, name := range accountColocated {
		prefix[name+"."] = "account."
	}
	for _, pair := range independentServices {
		if len(pair) != 2 || pair[0] == "" || pair[1] == "" {
			continue
		}
		prefix[pair[0]+"."] = pair[1] + "."
	}
	return func(short string) string {
		for p, sv := range prefix {
			if strings.HasPrefix(short, p) {
				if sv == "" {
					return short
				}
				return sv + short
			}
		}
		return short
	}
}

func passwordOrDefault(p string) string {
	if p != "" {
		return p
	}
	return "password"
}

func loginAndGetToken(c *client.Client, rt func(string) string, data []byte) (string, error) {
	route := rt("account.login")
	id, err := c.SendRequest(route, data)
	if err != nil {
		return "", err
	}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-deadline:
			return "", fmt.Errorf("timeout waiting for %s", route)
		case msg := <-c.MsgChannel():
			if msg == nil {
				continue
			}
			if msg.Type == message.Response && msg.ID == id {
				if msg.Err {
					return "", fmt.Errorf("%s: %s", route, string(msg.Data))
				}
				var resp struct {
					Code  int    `json:"code"`
					Token string `json:"token"`
					Msg   string `json:"msg"`
				}
				if err := json.Unmarshal(msg.Data, &resp); err != nil {
					return "", err
				}
				if err := checkResponseCode(route, msg.Data); err != nil {
					return "", err
				}
				fmt.Printf("< %s %s\n", route, string(msg.Data))
				return resp.Token, nil
			}
			printPush(msg)
		}
	}
}

func request(c *client.Client, route string, data []byte) error {
	if data == nil {
		data = []byte("{}")
	}
	id, err := c.SendRequest(route, data)
	if err != nil {
		return err
	}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-deadline:
			return fmt.Errorf("timeout waiting for %s", route)
		case msg := <-c.MsgChannel():
			if msg == nil {
				continue
			}
			if msg.Type == message.Response && msg.ID == id {
				if msg.Err {
					return fmt.Errorf("%s: %s", route, string(msg.Data))
				}
				if err := checkResponseCode(route, msg.Data); err != nil {
					return err
				}
				fmt.Printf("< %s %s\n", route, string(msg.Data))
				return nil
			}
			printPush(msg)
		}
	}
}

func drainPushes(c *client.Client) {
	for msg := range c.MsgChannel() {
		if msg == nil {
			continue
		}
		printPush(msg)
	}
}

func checkResponseCode(route string, data []byte) error {
	var envelope struct {
		Code   int    `json:"code"`
		Msg    string `json:"msg"`
		Result string `json:"result"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil
	}
	if envelope.Code == 0 || envelope.Code == 200 {
		return nil
	}
	detail := envelope.Msg
	if detail == "" {
		detail = envelope.Result
	}
	if detail != "" {
		return fmt.Errorf("%s: %s", route, detail)
	}
	return fmt.Errorf("%s: code %d", route, envelope.Code)
}

func printPush(msg *message.Message) {
	switch msg.Route {
	case "onMessage":
		var m struct {
			Name    string `json:"name"`
			Content string `json:"content"`
		}
		_ = json.Unmarshal(msg.Data, &m)
		fmt.Printf("[%s] %s\n", m.Name, m.Content)
	case "onNewUser":
		var m struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(msg.Data, &m)
		fmt.Printf("* %s\n", m.Content)
	case "onMembers":
		fmt.Printf("* members %s\n", string(msg.Data))
	case "onKicked":
		fmt.Printf("* kicked %s\n", string(msg.Data))
	case "onError":
		fmt.Printf("! error %s\n", string(msg.Data))
	default:
		if msg.Type == message.Push || msg.Type == message.Notify {
			fmt.Printf("< push %s %s\n", msg.Route, string(msg.Data))
		}
	}
}
