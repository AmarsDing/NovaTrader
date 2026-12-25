// factoreval 在本地 A 股日线上评测多因子组合与现有规则策略，扣费、样本外、可重复。
//
// 三个阶段按顺序跑，各自只读到该阶段截止日的数据：
//
//	factoreval -stage select   -data <clean 目录> -out <结果目录>   选择段：16 组配置取前 4
//	factoreval -stage validate …                                    验证段：定配置和仓位闸门
//	factoreval -stage test     …                                    最终测试段：每个结果目录只能打开一次
//	factoreval -stage repeat   …                                    用已锁定的方案重算测试段，核对是否逐位一致
//	factoreval -stage explore  …                                    事后分析：分数十档的收益，只读到验证段末
//
// 方案（切分、配置、判据）写在结果目录的 PLAN.md，常量在 plan.go。数据只供研究，不随仓库分发。
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"server/pkg/factor"
)

func main() {
	stage := flag.String("stage", "", "select | validate | test | repeat | explore")
	data := flag.String("data", "", "清洗后的日线目录")
	out := flag.String("out", "", "结果目录")
	workers := flag.Int("workers", 2, "并发数")
	flag.Parse()
	factor.Workers = *workers
	t0 := time.Now()
	if err := run(*stage, *data, *out); err != nil {
		log.Fatal(err)
	}
	log.Printf("%s done in %s", *stage, time.Since(t0).Round(time.Second))
}

func run(stage, data, out string) error {
	if data == "" || out == "" {
		return errors.New("-data and -out are required")
	}
	switch stage {
	case "select":
		return runSelect(data, out)
	case "validate":
		return runValidate(data, out)
	case "test", "repeat":
		return runTest(data, out, stage == "repeat")
	case "explore":
		return runExplore(data, out)
	}
	return fmt.Errorf("unknown stage %q", stage)
}

func writeJSON(dir, name string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), append(b, '\n'), 0o644)
}

func readJSON(dir, name string, v any) error {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
