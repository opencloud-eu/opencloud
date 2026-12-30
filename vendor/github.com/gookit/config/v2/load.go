package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dario.cat/mergo"
	"github.com/gookit/goutil/errorx"
	"github.com/gookit/goutil/fsutil"
)

// LoadFiles load one or multi files, will fire OnLoadData event
//
// Usage:
//
//	config.LoadFiles(file1, file2, ...)
func LoadFiles(sourceFiles ...string) error { return dc.LoadFiles(sourceFiles...) }

// LoadFiles load and parse config files, will fire OnLoadData event
func (c *Config) LoadFiles(sourceFiles ...string) error {
	return c.writeAndHook(OnLoadData, func() error {
		return c.loadFiles(sourceFiles)
	})
}

// loadFiles load and parse config files, the caller must hold the data lock.
func (c *Config) loadFiles(sourceFiles []string) (err error) {
	for _, file := range sourceFiles {
		if err = c.loadFile(file, false, ""); err != nil {
			return
		}
	}
	return
}

// LoadExists load one or multi files, will ignore not exist
//
// Usage:
//
//	config.LoadExists(file1, file2, ...)
func LoadExists(sourceFiles ...string) error { return dc.LoadExists(sourceFiles...) }

// LoadExists load and parse config files, but will ignore not exists file.
func (c *Config) LoadExists(sourceFiles ...string) error {
	return c.writeAndHook(OnLoadData, func() error {
		for _, file := range sourceFiles {
			if file == "" {
				continue
			}

			if err := c.loadFile(file, true, ""); err != nil {
				return err
			}
		}
		return nil
	})
}

// FileFilterFn for check file is should load.
type FileFilterFn func(file string, c *Config) (shouldLoad bool, format string)

// LoadFilesByFilter load one or multi files by give filter checked, will fire OnLoadData event
func LoadFilesByFilter(configFiles []string, filter FileFilterFn) error {
	return dc.LoadFilesByFilter(configFiles, filter)
}

// LoadFilesByFilter load one or multi files by give filter checked, will fire OnLoadData event
//   - `filter` return format can be emtpy, will auto detect it by file extension
func (c *Config) LoadFilesByFilter(configFiles []string, filter FileFilterFn) error {
	// tip: run the filter before the data lock is held, it's a user callback and may
	// call the getter methods.
	loadFiles := make([]string, 0, len(configFiles))
	formats := make([]string, 0, len(configFiles))
	for _, file := range configFiles {
		shouldLoad, format := filter(file, c)
		if !shouldLoad {
			continue
		}

		loadFiles = append(loadFiles, file)
		formats = append(formats, format)
	}

	if len(loadFiles) == 0 {
		return nil
	}

	return c.writeAndHook(OnLoadData, func() error {
		for i, file := range loadFiles {
			if err := c.loadFile(file, false, formats[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

// LoadRemote load config data from remote URL.
func LoadRemote(format, url string) error { return dc.LoadRemote(format, url) }

// LoadRemote load config data from remote URL.
//
// Usage:
//
//	c.LoadRemote(config.JSON, "http://abc.com/api-config.json")
func (c *Config) LoadRemote(format, url string) (err error) {
	// create http client
	client := http.Client{Timeout: 300 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}

	//noinspection GoUnhandledErrorResult
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("fetch remote config error, reply status code is %d", resp.StatusCode)
	}

	// read response content. tip: the request is not run under the data lock
	bts, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	return c.writeAndHook(OnLoadData, func() error {
		if err := c.parseSourceCode(format, bts); err != nil {
			return err
		}
		c.loadedUrls = append(c.loadedUrls, url)
		return nil
	})
}

// LoadOSEnv load data from OS ENV
//
// Deprecated: please use LoadOSEnvs()
func LoadOSEnv(keys []string, keyToLower bool) { dc.LoadOSEnv(keys, keyToLower) }

// LoadOSEnv load data from os ENV
//
// Deprecated: please use Config.LoadOSEnvs()
func (c *Config) LoadOSEnv(keys []string, keyToLower bool) {
	for _, key := range keys {
		// NOTICE: if is Windows os, os.Getenv() Key is not case-sensitive
		val := os.Getenv(key)
		if keyToLower {
			key = strings.ToLower(key)
		}
		_ = c.Set(key, val)
	}
	c.fireHookScoped(OnLoadData)
}

// LoadOSEnvs load data from OS ENVs. see Config.LoadOSEnvs
func LoadOSEnvs(nameToKeyMap map[string]string) { dc.LoadOSEnvs(nameToKeyMap) }

// LoadOSEnvs load data from os ENVs. format: `{ENV_NAME: config_key}`
//
//   - `config_key` allow use key path. eg: `{"DB_USERNAME": "db.username"}`
func (c *Config) LoadOSEnvs(nameToKeyMap map[string]string) {
	for name, cfgKey := range nameToKeyMap {
		if val := os.Getenv(name); val != "" {
			if cfgKey == "" {
				cfgKey = strings.ToLower(name)
			}
			_ = c.Set(cfgKey, val)
		}
	}

	c.fireHookScoped(OnLoadData)
}

// LoadOSEnvByFilter load OS ENVs by custom fitler func. eg: use for load ENV by prefix.
func LoadOSEnvByFilter(filterFn func(key string) (loadIt bool, cfgKey string)) {
	dc.LoadOSEnvByFilter(filterFn)
}

// LoadOSEnvByFilter load OS ENVs by custom fitler func. eg: use for load ENV by prefix.
//
//   - `filterFn` return cfgKey can be empty, will use key instead.
func (c *Config) LoadOSEnvByFilter(filterFn func(key string) (loadIt bool, cfgKey string)) {
	for _, str := range os.Environ() {
		// do not trim the value, keep it same as the LoadOSEnv()
		key, val, _ := strings.Cut(str, "=")
		if loadIt, cfgKey := filterFn(key); loadIt {
			if cfgKey == "" {
				cfgKey = strings.ToLower(key)
			}

			_ = c.Set(cfgKey, val)
		}
	}

	c.fireHookScoped(OnLoadData)
}

// support bound types for CLI flags vars
var validTypes = map[string]int{
	"int":  1,
	"uint": 1,
	"bool": 1,
	// string is default
	"string": 1,
}

// LoadFlags load data from cli flags. see Config.LoadFlags
func LoadFlags(defines []string) error { return dc.LoadFlags(defines) }

// LoadFlags parse command line arguments, based on provide keys.
//
// Usage:
//
//	// 'debug' flag is bool type
//	c.LoadFlags([]string{"env", "debug:bool"})
//	// can with flag desc message
//	c.LoadFlags([]string{"env:set the run env"})
//	c.LoadFlags([]string{"debug:bool:set debug mode"})
//	// can set value to map key. eg: myapp --map1.sub-key=val
//	c.LoadFlags([]string{"--map1.sub-key"})
func (c *Config) LoadFlags(defines []string) (err error) {
	hash := map[string]int8{}

	// bind vars
	for _, str := range defines {
		key, typ, desc := parseVarNameAndType(str)
		if desc == "" {
			desc = "config flag " + key
		}

		switch typ {
		case "int":
			ptr := new(int)
			flag.IntVar(ptr, key, c.Int(key), desc)
			hash[key] = 0
		case "uint":
			ptr := new(uint)
			flag.UintVar(ptr, key, c.Uint(key), desc)
			hash[key] = 0
		case "bool":
			ptr := new(bool)
			flag.BoolVar(ptr, key, c.Bool(key), desc)
			hash[key] = 0
		default: // as string
			ptr := new(string)
			flag.StringVar(ptr, key, c.String(key), desc)
			hash[key] = 0
		}
	}

	// parse and collect
	flag.Parse()
	flag.Visit(func(f *flag.Flag) {
		name := f.Name
		// only get name in the keys.
		if _, ok := hash[name]; !ok {
			return
		}

		// if f.Value implement the flag.Getter, read typed value
		if gtr, ok := f.Value.(flag.Getter); ok {
			_ = c.Set(name, gtr.Get())
			// } else { // TIP: basic type flag always implements Getter interface
			// 	_ = c.Set(name, f.Value.String()) // ignore error
		}
	})

	c.fireHookScoped(OnLoadData)
	return
}

// LoadData load one or multi data
func LoadData(dataSource ...any) error { return dc.LoadData(dataSource...) }

// LoadData load data from map OR struct
//
// The dataSources type allow:
//   - map[string]any
//   - map[string]string
func (c *Config) LoadData(dataSources ...any) (err error) {
	if c.opts.Delimiter == 0 {
		c.opts.Delimiter = defaultDelimiter
	}

	return c.writeAndHook(OnLoadData, func() error {
		for _, ds := range dataSources {
			if smp, ok := ds.(map[string]string); ok {
				c.loadSMap(smp)
				continue
			}

			if err := mergo.Merge(&c.data, ds, c.opts.MergeOptions...); err != nil {
				return errorx.WithStack(err)
			}
		}
		return nil
	})
}

// LoadSMap to config
func (c *Config) LoadSMap(smp map[string]string) {
	_ = c.writeAndHook(OnLoadData, func() error {
		c.loadSMap(smp)
		return nil
	})
}

// loadSMap set the map data to config, the caller must hold the data lock.
func (c *Config) loadSMap(smp map[string]string) {
	if c.data == nil && len(smp) > 0 {
		c.data = make(map[string]any, len(smp))
	}
	for k, v := range smp {
		c.data[k] = v
	}
}

// LoadSources load one or multi byte data
func LoadSources(format string, src []byte, more ...[]byte) error {
	return dc.LoadSources(format, src, more...)
}

// LoadSources load data from byte content.
//
// Usage:
//
//	config.LoadSources(config.Yaml, []byte(`
//	  name: blog
//	  arr:
//		key: val
//
// `))
func (c *Config) LoadSources(format string, src []byte, more ...[]byte) (err error) {
	return c.writeAndHook(OnLoadData, func() error {
		if err := c.parseSourceCode(format, src); err != nil {
			return err
		}

		for _, sc := range more {
			if err := c.parseSourceCode(format, sc); err != nil {
				return err
			}
		}
		return nil
	})
}

// LoadStrings load one or multi string
func LoadStrings(format string, str string, more ...string) error {
	return dc.LoadStrings(format, str, more...)
}

// LoadStrings load data from source string content.
func (c *Config) LoadStrings(format string, str string, more ...string) (err error) {
	return c.writeAndHook(OnLoadData, func() error {
		if err := c.parseSourceCode(format, []byte(str)); err != nil {
			return err
		}

		for _, s := range more {
			if err := c.parseSourceCode(format, []byte(s)); err != nil {
				return err
			}
		}
		return nil
	})
}

// LoadFilesByFormat load one or multi config files by give format, will fire OnLoadData event
func LoadFilesByFormat(format string, configFiles ...string) error {
	return dc.LoadFilesByFormat(format, configFiles...)
}

// LoadFilesByFormat load one or multi files by give format, will fire OnLoadData event
func (c *Config) LoadFilesByFormat(format string, configFiles ...string) error {
	return c.writeAndHook(OnLoadData, func() error {
		for _, file := range configFiles {
			if err := c.loadFile(file, false, format); err != nil {
				return err
			}
		}
		return nil
	})
}

// LoadExistsByFormat load one or multi files by give format, will fire OnLoadData event
func LoadExistsByFormat(format string, configFiles ...string) error {
	return dc.LoadExistsByFormat(format, configFiles...)
}

// LoadExistsByFormat load one or multi files by give format, will fire OnLoadData event
func (c *Config) LoadExistsByFormat(format string, configFiles ...string) error {
	return c.writeAndHook(OnLoadData, func() error {
		for _, file := range configFiles {
			if err := c.loadFile(file, true, format); err != nil {
				return err
			}
		}
		return nil
	})
}

// LoadOptions for load config from dir.
type LoadOptions struct {
	// DataKey use for load config from dir.
	// see https://github.com/gookit/config/issues/173
	DataKey string
}

// LoadOptFn type func
type LoadOptFn func(lo *LoadOptions)

func newLoadOptions(loFns []LoadOptFn) *LoadOptions {
	lo := &LoadOptions{}
	for _, fn := range loFns {
		fn(lo)
	}
	return lo
}

// LoadFromDir Load custom format files from the given directory, the file name will be used as the key.
//
// Example:
//
//	// file: /somedir/task.json
//	LoadFromDir("/somedir", "json")
//
//	// after load
//	Config.data = map[string]any{"task": file data}
func LoadFromDir(dirPath, format string, loFns ...LoadOptFn) error {
	return dc.LoadFromDir(dirPath, format, loFns...)
}

// LoadFromDir Load custom format files from the given directory, the file name will be used as the key.
//
// NOTE: will not be reloaded on call ReloadFiles(), if data loaded by the method.
//
// Example:
//
//	// file: /somedir/task.json , will use filename 'task' as key
//	Config.LoadFromDir("/somedir", "json")
//
//	// after load, the data will be:
//	Config.data = map[string]any{"task": {file data}}
func (c *Config) LoadFromDir(dirPath, format string, loFns ...LoadOptFn) (err error) {
	extName := "." + format
	extLen := len(extName)

	lo := newLoadOptions(loFns)
	dirData := make(map[string]any)
	dataList := make([]map[string]any, 0, 8)

	err = fsutil.FindInDir(dirPath, func(fPath string, ent fs.DirEntry) error {
		baseName := ent.Name()
		if strings.HasSuffix(baseName, extName) {
			data, err := c.parseSourceToMap(format, fsutil.MustReadFile(fPath))
			if err != nil {
				return err
			}

			// filename without ext.
			onlyName := baseName[:len(baseName)-extLen]
			if lo.DataKey != "" {
				dataList = append(dataList, data)
			} else {
				dirData[onlyName] = data
			}

			// TODO use file name as key, it cannot be reloaded. So, cannot append to loadedFiles
			// c.loadedFiles = append(c.loadedFiles, fPath)
		}
		return nil
	})

	if err != nil {
		return err
	}
	if lo.DataKey != "" {
		dirData[lo.DataKey] = dataList
	}

	if len(dirData) == 0 {
		return nil
	}

	return c.writeAndHook(OnLoadData, func() error {
		return c.loadDataMap(dirData)
	})
}

// ReloadFiles reload config data use loaded files
func ReloadFiles() error { return dc.ReloadFiles() }

// ReloadFiles reload config data use loaded files. use on watching loaded files change
func (c *Config) ReloadFiles() (err error) {
	files := c.loadedFiles
	if len(files) == 0 {
		return
	}

	// tip: the same lock order as Config.writeAndHook(), but the OnReloadData event is
	// not fired when the reload is failed.
	c.hookMu.Lock()
	defer c.hookMu.Unlock()

	var bakData map[string]any
	c.lock.Lock()
	c.reloading = true
	bakData = c.data
	c.data = make(map[string]any)

	err = c.loadFiles(files)
	c.reloading = false
	if err != nil {
		// revert to the back up data on error
		c.data = bakData
	}
	c.ClearCaches()
	c.lock.Unlock()

	if err == nil {
		c.fireHook(OnReloadData)
	}
	return
}

// load config file, will fire OnLoadData event
//   - loadExist=false will return error on file not exists
//   - the caller must hold the data lock.
func (c *Config) loadFile(file string, loadExist bool, format string) (err error) {
	fd, err := os.Open(file)
	if err != nil {
		// skip not exist file
		if os.IsNotExist(err) && loadExist {
			return nil
		}
		return err
	}
	//noinspection GoUnhandledErrorResult
	defer fd.Close()

	// read file content
	bts, err := io.ReadAll(fd)
	if err == nil {
		// get format for file ext
		if format == "" {
			format = strings.Trim(filepath.Ext(file), ".")
		}

		// parse file content
		if err = c.parseSourceCode(format, bts); err != nil {
			return
		}

		if !c.reloading {
			c.loadedFiles = append(c.loadedFiles, file)
		}
	}
	return
}

// parse config source code to Config. the caller must hold the data lock.
func (c *Config) parseSourceCode(format string, blob []byte) (err error) {
	data, err := c.parseSourceToMap(format, blob)
	if err != nil {
		return err
	}

	return c.loadDataMap(data)
}

// loadDataMap merge the data map to config data. the caller must hold the data lock,
// and fire the OnLoadData event by itself.
func (c *Config) loadDataMap(data map[string]any) (err error) {
	// first: init config data
	if len(c.data) == 0 {
		c.data = data
	} else {
		// again ... will merge data
		err = mergo.Merge(&c.data, data, c.opts.MergeOptions...)
	}
	return err
}

// parse config source code to Config.
func (c *Config) parseSourceToMap(format string, blob []byte) (map[string]any, error) {
	format = c.resolveFormat(format)
	decode := c.decoders[format]
	if decode == nil {
		return nil, errors.New("not register decoder for the format: " + format)
	}

	if c.opts.Delimiter == 0 {
		c.opts.Delimiter = defaultDelimiter
	}

	// decode content to data
	data := make(map[string]any)

	if err := decode(blob, &data); err != nil {
		return nil, err
	}
	return data, nil
}
