# go-sqlite-zstd

纯 Go 实现的 SQLite 扩展，提供基于字典的透明行级 zstd 压缩。无 cgo 依赖。

复刻于 [phiresky/sqlite-zstd](https://github.com/phiresky/sqlite-zstd) 项目 (Rust)。

> 该项目由 AI 开发

## 工作原理

不替换 SQLite 的 VFS 层，而是通过 **视图 + 触发器** 包裹原始表。新写入的数据原样存储，由增量维护异步压缩。

```
原始表       -->  重命名为 _table_zstd
视图         -->  同名，对压缩列调用 zstd_decompress_col()
INSTEAD OF 触发器  -->  拦截 INSERT/UPDATE/DELETE，管理压缩标记
增量维护     -->  训练字典、分块压缩
```

## 用法

数据库连接由用户代码建立。两种驱动适配器（`ncruces/sqlitezstd`、`zombiezen/sqlitezstd`）为独立的正式包子目录（`src/ncruces/sqlitezstd/`、`src/zombiezen/sqlitezstd/`），业务代码只需引用对应适配器包与 sqlite 库本体，也可按 `core.Conn` 接口自行适配任意 sqlite 库。

### 方式一：ncruces/go-sqlite3

完整示例见 `example/ncruces/main.go`。核心用法：

```go
import (
    "github.com/ncruces/go-sqlite3"
    "github.com/ApliNi/go-sqlite-zstd/core"
    "github.com/ApliNi/go-sqlite-zstd/ncruces/sqlitezstd" // 适配器包，见 src/ncruces/sqlitezstd/
)

db, _ := sqlite3.Open(":memory:")
defer db.Close()

core.Register(&sqlitezstd.Conn{Conn: db}) // 注册扩展函数
```

### 方式二：zombiezen.com/go/sqlite

完整示例见 `example/zombiezen/main.go`。核心用法：

```go
import (
    "zombiezen.com/go/sqlite"
    "github.com/ApliNi/go-sqlite-zstd/core"
    "github.com/ApliNi/go-sqlite-zstd/zombiezen/sqlitezstd" // 适配器包，见 src/zombiezen/sqlitezstd/
)

db, _ := sqlite.OpenConn(":memory:")
defer db.Close()

core.Register(&sqlitezstd.Conn{Conn: db}) // 注册扩展函数
```

## SQL 函数

| 函数 | 说明 |
|------|------|
| `zstd_compress(data, level, dict, compact)` | 压缩数据，可选字典 |
| `zstd_decompress(data, is_text, dict, compact)` | 解压数据 |
| `zstd_compress_col(data, level, dict, compact)` | NULL 安全的列压缩 |
| `zstd_decompress_col(data, is_text, dict, compact)` | NULL 安全的列解压 |
| `zstd_train_dict_and_save(data, size, samples, key)` | 从聚集中训练字典并保存 |
| `zstd_enable_transparent(config)` | 对表列启用透明压缩 |
| `zstd_incremental_maintenance(timeout, db_load)` | 执行增量压缩维护 |

### 配置选项

```json
{
    "table": "events",
    "column": "data",
    "compression_level": 3,
    "dict_chooser": "strftime('%Y-%m', created)",
    "min_dict_size_bytes_for_training": 5000,
    "dict_size_ratio": 0.01,
    "train_dict_samples_ratio": 100,
    "incremental_compression_step_bytes": 1677721
}
```

## 压缩率

测试数据：2000 行、每行约 650 字节的 JSON 日志条目。

- 原始数据：1.29 MB
- 压缩后：118 KB
- 压缩率：90.9%

## 支持的 SQLite 驱动

本扩展需要在自定义函数回调内执行 SQL（DDL / DML），并非所有 Go SQLite 库都具备此能力。以下为兼容性总结：

| 库 | 实现方式 | `ctx.Conn()` | 状态 |
|---|---|---|---|
| [ncruces/go-sqlite3](https://github.com/ncruces/go-sqlite3) | wasm2go 纯 Go | 有 | 支持 |
| [zombiezen.com/go-sqlite](https://pkg.go.dev/zombiezen.com/go-sqlite) | modernc 纯 Go | 有 | 支持 |

**原因**：SQLite 通过 `sqlite3_context_db_handle()` 允许 UDF 内获取连接并执行 SQL。ncruces 和 zombiezen 封装了此接口；mattn、crawshaw 的回调签名不含 context 参数，modernc 的 context 结构体为空壳。

## 依赖

核心包 `core` 仅依赖 [klauspost/compress](https://github.com/klauspost/compress)。

## 限制

- 不支持作为索引一部分的列
- `compact` 模式仅去除 magic bytes + CRC（不去除 dictid），每行节省 5-8 字节（Rust 版节省 8-12 字节）
- 表必须有主键
- 对原始表执行 DDL 变更需先删除视图再重建
