package httpjson

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/antchfx/jsonquery"
	"github.com/antchfx/xpath"

	"github.com/helmfile/vals/pkg/api"
	"github.com/helmfile/vals/pkg/log"
)

type provider struct {
	// Keeping track of httpjson services since we need a service per url
	log        *log.Logger
	docs       map[string]*jsonquery.Node
	protocol   string
	floatAsInt bool
	// docsMu guards the docs map so concurrent callers don't race while
	// reading or writing it. It is not held during document fetching, so
	// different URLs can be fetched in parallel.
	docsMu sync.Mutex
}

func New(l *log.Logger, cfg api.StaticConfig) *provider {
	p := &provider{
		log: l,
	}

	// Should the protocol be insecure i.e. http
	insecureArg := cfg.String("insecure")
	p.protocol = "https"
	if insecureArg == "true" {
		p.protocol = "http"
	}

	// By default JSON will return large integers as float64
	floatAsIntArg := cfg.String("floatAsInt")
	p.floatAsInt = false
	if floatAsIntArg == "true" {
		p.floatAsInt = true
	}

	// Initialize docs map to store the json object for use multiple times
	if len(p.docs) == 0 {
		p.docs = make(map[string]*jsonquery.Node)
	}

	return p
}

func GetXpathFromUri(uri string) (xpathExpression string, err error) {
	paths := strings.Split(uri, "#/")
	if len(paths) == 1 {
		return "", fmt.Errorf("no xpath expression found in uri: %s", uri)
	}
	_, err = xpath.Compile(paths[1])
	if err != nil {
		return "", fmt.Errorf("unable to compile xpath expression '%s' from uri: %s", xpathExpression, uri)
	}
	xpathExpression = paths[1]

	return xpathExpression, nil
}

func GetUrlFromUri(uri string, protocol string) (string, error) {
	// Remove httpjson:// prefix
	trimmedUrl := strings.TrimPrefix(uri, "httpjson://")
	// Remove xpath suffix
	trimmedUrl = strings.Split(trimmedUrl, "#/")[0]

	fullURL := fmt.Sprintf("%s://%s", protocol, trimmedUrl)

	parsedUrl, parseErr := url.Parse(fullURL)
	if parseErr != nil {
		return "", fmt.Errorf("invalid URL: %s, error: %s", fullURL, parseErr.Error())
	}

	if parsedUrl.Host == "" {
		return "", fmt.Errorf("no domain found in uri: %s", uri)
	}

	query := parsedUrl.Query()

	for _, key := range []string{"insecure", "floatAsInt"} {
		query.Del(key)
	}

	parsedUrl.RawQuery = query.Encode()

	return parsedUrl.String(), nil
}

func (p *provider) GetJsonDoc(url string) error {
	_, err := p.getJsonDoc(url)
	return err
}

func (p *provider) getJsonDoc(url string) (*jsonquery.Node, error) {
	p.docsMu.Lock()
	doc, ok := p.docs[url]
	p.docsMu.Unlock()
	if ok {
		return doc, nil
	}

	doc, err := jsonquery.LoadURL(url)
	if err != nil {
		return nil, fmt.Errorf("error fetching json document at %v: %w", url, err)
	}
	p.log.Debugf("httpjson: successfully retrieved JSON data from: %s", url)

	// Concurrent callers may have fetched the same URL in the meantime,
	// so keep the first stored document as the canonical one.
	p.docsMu.Lock()
	defer p.docsMu.Unlock()
	if cached, ok := p.docs[url]; ok {
		return cached, nil
	}
	p.docs[url] = doc

	return doc, nil
}

func (p *provider) GetString(uri string) (string, error) {
	url, err := GetUrlFromUri(uri, p.protocol)
	if err != nil {
		return "", err
	}
	doc, err := p.getJsonDoc(url)
	if err != nil {
		return "", err
	}
	xpathQuery, err := GetXpathFromUri(uri)
	if err != nil {
		return "", err
	}

	returnValue := ""
	var values []string
	node, err := jsonquery.Query(doc, xpathQuery)
	if err != nil {
		return "", fmt.Errorf("error querying the xpath expression %s, error: %s", xpathQuery, err)
	}

	if node == nil {
		return "", fmt.Errorf("unable to query doc for value with xpath query using %v", uri)
	}

	if node.FirstChild == nil {
		return "", fmt.Errorf("location %v is an empty object or array at %v", xpathQuery, url)
	}

	if node.FirstChild.Data != node.LastChild.Data {
		return "", fmt.Errorf("location %v has child nodes at %v, please use a more granular query", xpathQuery, url)
	}

	childNodesLength := countChildNodes(node)

	if childNodesLength > 1 {
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			value, err := scalarString(child)
			if err != nil {
				return "", fmt.Errorf("location %v at %v: %w", xpathQuery, url, err)
			}
			values = append(values, value)
		}
		returnValue = strings.Join(values, ",")
	} else {
		returnValue, err = scalarString(node.FirstChild)
		if err != nil {
			return "", fmt.Errorf("location %v at %v: %w", xpathQuery, url, err)
		}
	}

	if p.floatAsInt {
		intValue, err := strconv.ParseFloat(returnValue, 64)
		if err != nil {
			return "", fmt.Errorf("unable to convert possible float to int for value: %v", returnValue)
		}
		returnValue = fmt.Sprintf("%.0f", intValue)
	}

	return returnValue, nil
}

// scalarString returns the JSON string, number or boolean held by node as a string.
// jsonquery keeps the decoded JSON type of a value, so it is not always a string.
func scalarString(node *jsonquery.Node) (string, error) {
	switch value := node.Value().(type) {
	case map[string]any, []any:
		return "", fmt.Errorf("expected a scalar value but found %T, please use a more granular query", value)
	default:
		return fmt.Sprintf("%v", value), nil
	}
}

func countChildNodes(node *jsonquery.Node) int {
	// Check if there are more child nodes i.e. keys under this json key
	count := 0
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		count++
	}
	return count
}

func (p *provider) GetStringMap(key string) (map[string]any, error) {
	return nil, fmt.Errorf("we should not be in the GetStringMap method")
}
