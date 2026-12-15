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
	sendMsg := flag.String("send", "", "send one chat message then exit (non-interactive)")
	expectPush := flag.String("expect-push", "", "wait for onMessage containing this substring then exit")
	timeoutSec := flag.Int("timeout", 15, "seconds for --expect-push / --send wait")
	flag.Parse()

	username := strings.TrimSpace(*user)
	password := strings.TrimSpace(*pass)
	if username == "" {
		fmt.Fprintln(os.Stderr, "usage: client --addr host:port --user name [--password pass] [--register] [--cluster] [--send msg] [--expect-push substr]")
		os.Exit(2)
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

	if err := request(c, rt("room.join"), nil); err != nil {
		fmt.Fprintf(os.Stderr, "join: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("logged in as %s via %s (cluster=%v)\n", username, *addr, *cluster)

	expect := strings.TrimSpace(*expectPush)
	send := strings.TrimSpace(*sendMsg)
	timeout := time.Duration(*timeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 15 * time.Second
	}

	if expect != "" {
		if err := waitForPush(c, expect, timeout); err != nil {
			fmt.Fprintf(os.Stderr, "expect-push: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("got expected push containing %q\n", expect)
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

	fmt.Println("type a message and press Enter; Ctrl+D to quit")

	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			continue
		}
		body, _ := json.Marshal(map[string]string{"content": text})
		if err := c.SendNotify(rt("room.message"), body); err != nil {
			fmt.Fprintf(os.Stderr, "send: %v\n", err)
		}
	}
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

// newRouter 将短路由映射为集群三元组：serverType.service.method。
// 单体（Standalone，server type=connector）用两段短路由即可。
func newRouter(cluster bool) func(string) string {
	if !cluster {
		return func(short string) string { return short }
	}
	// 业务挂在哪个 --type 进程上，就以该 type 为 SvType。
	// accountColocated：与 account 同进程的短路由前缀（脚手架追加）。
	accountColocated := []string{
		// scaffold:account-services:begin
		"mailbox",
		"friends",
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
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil
	}
	if envelope.Code == 0 || envelope.Code == 200 {
		return nil
	}
	if envelope.Msg != "" {
		return fmt.Errorf("%s: %s", route, envelope.Msg)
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
	default:
		if msg.Type == message.Push || msg.Type == message.Notify {
			fmt.Printf("< push %s %s\n", msg.Route, string(msg.Data))
		}
	}
}
