package usage

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type collectorRESPClient struct {
	conn       net.Conn
	reader     *bufio.Reader
	timeout    time.Duration
	subscribed bool
}

var errCollectorSubscribeUnsupported = errors.New("CPA 不支持实时 SUBSCRIBE，采集不会回退到破坏性队列读取")

func dialCollectorSubscription(ctx context.Context, rawURL string) (*collectorRESPClient, error) {
	upstream, err := parseCollectorSubscriptionURL(rawURL)
	if err != nil {
		return nil, err
	}
	port := upstream.Port()
	if port == "" {
		switch upstream.Scheme {
		case "https", "rediss":
			port = "443"
		case "redis", "resp", "tcp":
			port = "8317"
		default:
			port = "80"
		}
	}
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	address := net.JoinHostPort(upstream.Hostname(), port)
	var conn net.Conn
	if upstream.Scheme == "https" || upstream.Scheme == "rediss" {
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: &tls.Config{ServerName: upstream.Hostname(), MinVersion: tls.VersionTLS12}}
		conn, err = tlsDialer.DialContext(ctx, "tcp", address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return nil, err
	}
	return &collectorRESPClient{conn: conn, reader: bufio.NewReader(conn), timeout: 8 * time.Second}, nil
}

func (c *collectorRESPClient) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *collectorRESPClient) Auth(key string) error {
	value, err := c.Do("AUTH", key)
	if err != nil {
		return err
	}
	if text, ok := value.(string); ok && strings.EqualFold(text, "OK") {
		return nil
	}
	return errors.New("CPA 返回无效的订阅鉴权响应")
}

func (c *collectorRESPClient) Do(args ...string) (any, error) {
	if c == nil || c.conn == nil {
		return nil, errors.New("RESP client is closed")
	}
	if c.subscribed {
		return nil, errors.New("RESP client is in subscribe mode")
	}
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return nil, err
	}
	if _, err := c.conn.Write(encodeCollectorRESPCommand(args)); err != nil {
		return nil, err
	}
	return c.readValue()
}

func (c *collectorRESPClient) Subscribe(channel string) error {
	if c == nil || c.conn == nil {
		return errors.New("RESP client is closed")
	}
	if c.subscribed {
		return errors.New("RESP client is already in subscribe mode")
	}
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return err
	}
	if _, err := c.conn.Write(encodeCollectorRESPCommand([]string{"SUBSCRIBE", channel})); err != nil {
		return err
	}
	value, err := c.readValue()
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "unknown command") || strings.Contains(lower, "unsupported") {
			return errCollectorSubscribeUnsupported
		}
		return err
	}
	frame, ok := value.([]any)
	if !ok || len(frame) < 3 {
		return errors.New("CPA 返回无效的 SUBSCRIBE 确认帧")
	}
	kind, _ := frame[0].(string)
	name, _ := frame[1].(string)
	if !strings.EqualFold(kind, "subscribe") || name != channel {
		return errors.New("CPA 返回无效的 SUBSCRIBE 确认帧")
	}
	c.subscribed = true
	return c.conn.SetDeadline(time.Time{})
}

func (c *collectorRESPClient) ReadMessage() (string, string, error) {
	if c == nil || c.conn == nil {
		return "", "", errors.New("RESP client is closed")
	}
	if !c.subscribed {
		return "", "", errors.New("RESP client is not in subscribe mode")
	}
	for {
		value, err := c.readValue()
		if err != nil {
			return "", "", err
		}
		switch frame := value.(type) {
		case []any:
			if len(frame) == 0 {
				continue
			}
			kind, _ := frame[0].(string)
			switch strings.ToLower(kind) {
			case "message":
				if len(frame) < 3 {
					return "", "", errors.New("CPA 返回无效的订阅消息帧")
				}
				channel, channelOK := frame[1].(string)
				payload, payloadOK := frame[2].(string)
				if !channelOK || !payloadOK {
					return "", "", errors.New("CPA 返回无效的订阅消息内容")
				}
				return channel, payload, nil
			case "subscribe", "unsubscribe", "pong":
				continue
			default:
				return "", "", errors.New("CPA 返回不支持的订阅帧类型")
			}
		case string:
			if strings.EqualFold(frame, "PONG") {
				continue
			}
			return "", "", errors.New("CPA 返回意外的订阅响应")
		default:
			return "", "", fmt.Errorf("unexpected RESP frame type: %T", frame)
		}
	}
}

func (c *collectorRESPClient) SendSubscribePing() error {
	if c == nil || c.conn == nil {
		return errors.New("RESP client is closed")
	}
	if !c.subscribed {
		return errors.New("RESP client is not in subscribe mode")
	}
	_, err := c.conn.Write(encodeCollectorRESPCommand([]string{"PING"}))
	return err
}

func (c *collectorRESPClient) SetReadDeadline(t time.Time) error {
	if c == nil || c.conn == nil {
		return errors.New("RESP client is closed")
	}
	return c.conn.SetReadDeadline(t)
}

func encodeCollectorRESPCommand(args []string) []byte {
	var builder strings.Builder
	builder.WriteByte('*')
	builder.WriteString(strconv.Itoa(len(args)))
	builder.WriteString("\r\n")
	for _, arg := range args {
		builder.WriteByte('$')
		builder.WriteString(strconv.Itoa(len(arg)))
		builder.WriteString("\r\n")
		builder.WriteString(arg)
		builder.WriteString("\r\n")
	}
	return []byte(builder.String())
}

func (c *collectorRESPClient) readValue() (any, error) {
	prefix, err := c.reader.ReadByte()
	if err != nil {
		return nil, err
	}
	switch prefix {
	case '+':
		return c.readLine()
	case '-':
		line, err := c.readLine()
		if err != nil {
			return nil, err
		}
		return nil, errors.New(line)
	case ':':
		line, err := c.readLine()
		if err != nil {
			return nil, err
		}
		return strconv.ParseInt(line, 10, 64)
	case '$':
		return c.readBulkString()
	case '*':
		return c.readArray()
	case '_':
		_, err := c.readLine()
		return nil, err
	default:
		return nil, fmt.Errorf("unsupported RESP prefix %q", prefix)
	}
}

func (c *collectorRESPClient) readLine() (string, error) {
	line, err := c.reader.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
}

func (c *collectorRESPClient) readBulkString() (any, error) {
	line, err := c.readLine()
	if err != nil {
		return nil, err
	}
	length, err := strconv.Atoi(line)
	if err != nil {
		return nil, err
	}
	if length == -1 {
		return nil, nil
	}
	if length < 0 || length > 256<<20 {
		return nil, errors.New("CPA 订阅消息长度超出支持范围")
	}
	data := make([]byte, length+2)
	if _, err := io.ReadFull(c.reader, data); err != nil {
		return nil, err
	}
	if string(data[length:]) != "\r\n" {
		return nil, errors.New("CPA 订阅消息终止符无效")
	}
	return string(data[:length]), nil
}

func (c *collectorRESPClient) readArray() (any, error) {
	line, err := c.readLine()
	if err != nil {
		return nil, err
	}
	length, err := strconv.Atoi(line)
	if err != nil {
		return nil, err
	}
	if length == -1 {
		return nil, nil
	}
	if length < 0 || length > 16 {
		return nil, errors.New("CPA 订阅帧长度无效")
	}
	result := make([]any, 0, length)
	for i := 0; i < length; i++ {
		value, err := c.readValue()
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, nil
}

func parseCollectorSubscriptionURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("upstream URL is empty")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, err
	}
	if parsed.Host == "" {
		return nil, errors.New("CPA 实时订阅地址无效")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" && parsed.Scheme != "redis" && parsed.Scheme != "resp" && parsed.Scheme != "tcp" && parsed.Scheme != "rediss" {
		return nil, fmt.Errorf("unsupported upstream scheme %q", parsed.Scheme)
	}
	return parsed, nil
}
