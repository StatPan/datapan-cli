package datago

import "net/url"

// Official endpoints checked 2027-01-02. Match the complete catalog identity; never infer a host or scheme.
var officialHTTPS = map[endpointIdentity]string{
	{"15001700", "비급여진료비용종별정보", "http://apis.data.go.kr/B551182/nonPaymentDamtInfoService/getNonPaymentItemClcdList"}:     "https://apis.data.go.kr/B551182/nonPaymentDamtInfoService/getNonPaymentItemClcdList",
	{"15001700", "비급여진료비용지역별정보", "http://apis.data.go.kr/B551182/nonPaymentDamtInfoService/getNonPaymentItemSidoCdList"}:  "https://apis.data.go.kr/B551182/nonPaymentDamtInfoService/getNonPaymentItemSidoCdList",
	{"15001700", "비급여항목병원목록(16.2월이전)", ""}:                                                                                "https://apis.data.go.kr/B551182/nonPaymentDamtInfoService/getNonPaymentItemHospList",
	{"15001700", "비급여항목병원목록상세(16.3월이후)", ""}:                                                                              "https://apis.data.go.kr/B551182/nonPaymentDamtInfoService/getNonPaymentItemHospDtlList",
	{"15001700", "비급여항목병원목록요약(16.3월이후)", ""}:                                                                              "https://apis.data.go.kr/B551182/nonPaymentDamtInfoService/getNonPaymentItemHospList2",
	{"15001700", "비급여항목코드조회(16.2월이전)", ""}:                                                                                "https://apis.data.go.kr/B551182/nonPaymentDamtInfoService/getNonPaymentItemCodeList",
	{"15001700", "비급여항목코드조회(16.3월이후)", ""}:                                                                                "https://apis.data.go.kr/B551182/nonPaymentDamtInfoService/getNonPaymentItemCodeList2",
	{"15012679", "양력일정보 조회", "http://apis.data.go.kr/B090041/openapi/service/LrsrCldInfoService/getSolCalInfo"}:           "https://apis.data.go.kr/B090041/openapi/service/LrsrCldInfoService/getSolCalInfo",
	{"15012679", "율리우스적일 정보조회", "http://apis.data.go.kr/B090041/openapi/service/LrsrCldInfoService/getJulDayInfo"}:        "https://apis.data.go.kr/B090041/openapi/service/LrsrCldInfoService/getJulDayInfo",
	{"15012679", "음력일정보 조회", "http://apis.data.go.kr/B090041/openapi/service/LrsrCldInfoService/getLunCalInfo"}:           "https://apis.data.go.kr/B090041/openapi/service/LrsrCldInfoService/getLunCalInfo",
	{"15012679", "특정 음력일 정보조회", "http://apis.data.go.kr/B090041/openapi/service/LrsrCldInfoService/getSpcifyLunCalInfo"}:  "https://apis.data.go.kr/B090041/openapi/service/LrsrCldInfoService/getSpcifyLunCalInfo",
	{"15059093", "기상관측일자료목록조회", "http://apis.data.go.kr/1360000/AsosDalyInfoService/getWthrDataList"}:                     "https://apis.data.go.kr/1360000/AsosDalyInfoService/getWthrDataList",
	{"15081073", "물환경 수질측정망 운영결과 DB", "http://apis.data.go.kr/1480523/WaterQualityService/getWaterMeasuringList"}:         "https://apis.data.go.kr/1480523/WaterQualityService/getWaterMeasuringList",
	{"15081073", "물환경 수질측정망 운영결과 월평균 DB", "http://apis.data.go.kr/1480523/WaterQualityService/getWaterMeasuringListMavg"}: "https://apis.data.go.kr/1480523/WaterQualityService/getWaterMeasuringListMavg",
	{"15081073", "방사성물질측정망 운영결과 DB", "http://apis.data.go.kr/1480523/WaterQualityService/getRadioActiveMaterList"}:        "https://apis.data.go.kr/1480523/WaterQualityService/getRadioActiveMaterList",
	{"15081073", "수질자동측정망 운영결과 DB", "http://apis.data.go.kr/1480523/WaterQualityService/getRealTimeWaterQualityList"}:     "https://apis.data.go.kr/1480523/WaterQualityService/getRealTimeWaterQualityList",
	{"15081073", "토양지하수 먹는물 공동시설 운영결과 DB", "http://apis.data.go.kr/1480523/WaterQualityService/getSgisDrinkWaterList"}:    "https://apis.data.go.kr/1480523/WaterQualityService/getSgisDrinkWaterList",
	{"15094277", "IP주소/AS번호의 국가코드 조회", "http://apis.data.go.kr/B551505/whois/ipas_country_code"}:                          "https://apis.data.go.kr/B551505/whois/ipas_country_code",
	{"15094277", "인터넷주소자원 중 AS번호의 등록정보 및 할당정보 조회", "http://apis.data.go.kr/B551505/whois/as_number"}:                      "https://apis.data.go.kr/B551505/whois/as_number",
	{"15094277", "인터넷주소자원 중 IP 주소의 등록정보 및 할당정보 조회", "http://apis.data.go.kr/B551505/whois/ip_address"}:                    "https://apis.data.go.kr/B551505/whois/ip_address",
	{"15094277", "인터넷주소자원 중 도메인 이름의 등록정보 및 할당정보 조회", "http://apis.data.go.kr/B551505/whois/domain_name"}:                  "https://apis.data.go.kr/B551505/whois/domain_name",
	{"15098547", "getAPTLttotPblancDetail", "/ApplyhomeInfoDetailSvc/v1/getAPTLttotPblancDetail"}:                         "https://api.odcloud.kr/api/ApplyhomeInfoDetailSvc/v1/getAPTLttotPblancDetail",
	{"15098547", "getAPTLttotPblancMdl", "/ApplyhomeInfoDetailSvc/v1/getAPTLttotPblancMdl"}:                               "https://api.odcloud.kr/api/ApplyhomeInfoDetailSvc/v1/getAPTLttotPblancMdl",
	{"15098547", "getRemndrLttotPblancDetail", "/ApplyhomeInfoDetailSvc/v1/getRemndrLttotPblancDetail"}:                   "https://api.odcloud.kr/api/ApplyhomeInfoDetailSvc/v1/getRemndrLttotPblancDetail",
	{"15098547", "getRemndrLttotPblancMdl", "/ApplyhomeInfoDetailSvc/v1/getRemndrLttotPblancMdl"}:                         "https://api.odcloud.kr/api/ApplyhomeInfoDetailSvc/v1/getRemndrLttotPblancMdl",
	{"15098547", "getUrbtyOfctlLttotPblancDetail", "/ApplyhomeInfoDetailSvc/v1/getUrbtyOfctlLttotPblancDetail"}:           "https://api.odcloud.kr/api/ApplyhomeInfoDetailSvc/v1/getUrbtyOfctlLttotPblancDetail",
	{"15098547", "getUrbtyOfctlLttotPblancMdl", "/ApplyhomeInfoDetailSvc/v1/getUrbtyOfctlLttotPblancMdl"}:                 "https://api.odcloud.kr/api/ApplyhomeInfoDetailSvc/v1/getUrbtyOfctlLttotPblancMdl",
	{"15098905", "getAPTLttotPblancCmpet", "/ApplyhomeInfoCmpetRtSvc/v1/getAPTLttotPblancCmpet"}:                          "https://api.odcloud.kr/api/ApplyhomeInfoCmpetRtSvc/v1/getAPTLttotPblancCmpet",
	{"15098905", "getAPTSpsplyReqstStus", "/ApplyhomeInfoCmpetRtSvc/v1/getAPTSpsplyReqstStus"}:                            "https://api.odcloud.kr/api/ApplyhomeInfoCmpetRtSvc/v1/getAPTSpsplyReqstStus",
	{"15098905", "getAptLttotPblancScore", "/ApplyhomeInfoCmpetRtSvc/v1/getAptLttotPblancScore"}:                          "https://api.odcloud.kr/api/ApplyhomeInfoCmpetRtSvc/v1/getAptLttotPblancScore",
	{"15098905", "getCancResplLttotPblancCmpet", "/ApplyhomeInfoCmpetRtSvc/v1/getCancResplLttotPblancCmpet"}:              "https://api.odcloud.kr/api/ApplyhomeInfoCmpetRtSvc/v1/getCancResplLttotPblancCmpet",
	{"15098905", "getOPTLttotPblancCmpet", "/ApplyhomeInfoCmpetRtSvc/v1/getOPTLttotPblancCmpet"}:                          "https://api.odcloud.kr/api/ApplyhomeInfoCmpetRtSvc/v1/getOPTLttotPblancCmpet",
	{"15098905", "getPblPvtRentLttotPblancCmpet", "/ApplyhomeInfoCmpetRtSvc/v1/getPblPvtRentLttotPblancCmpet"}:            "https://api.odcloud.kr/api/ApplyhomeInfoCmpetRtSvc/v1/getPblPvtRentLttotPblancCmpet",
	{"15098905", "getRemndrLttotPblancCmpet", "/ApplyhomeInfoCmpetRtSvc/v1/getRemndrLttotPblancCmpet"}:                    "https://api.odcloud.kr/api/ApplyhomeInfoCmpetRtSvc/v1/getRemndrLttotPblancCmpet",
	{"15098905", "getUrbtyOfctlLttotPblancCmpet", "/ApplyhomeInfoCmpetRtSvc/v1/getUrbtyOfctlLttotPblancCmpet"}:            "https://api.odcloud.kr/api/ApplyhomeInfoCmpetRtSvc/v1/getUrbtyOfctlLttotPblancCmpet",
	{"15113968", "serviceDetail", "/gov24/v3/serviceDetail"}:                                                              "https://api.odcloud.kr/api/gov24/v3/serviceDetail",
	{"15113968", "serviceList", "/gov24/v3/serviceList"}:                                                                  "https://api.odcloud.kr/api/gov24/v3/serviceList",
	{"15113968", "supportConditions", "/gov24/v3/supportConditions"}:                                                      "https://api.odcloud.kr/api/gov24/v3/supportConditions",
}

type endpointIdentity struct{ dataset, operation, source string }

// HTTPSAddress is also checked on the final URL after provider planning.
func HTTPSAddress(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && u.Opaque == ""
}

// ResolveCallOperation returns the effective operation and whether its address
// permits keyed calls. Retain rejected sources for diagnostics, never dispatch.
func ResolveCallOperation(spec Spec, op Operation) (Operation, bool) {
	if target, ok := officialHTTPS[endpointIdentity{spec.ID, op.Name, op.Endpoint}]; ok {
		op.Endpoint = target
	}
	return op, HTTPSAddress(op.Endpoint)
}

// CallOperation applies the same address policy to explicit and default selections.
func (s Spec) CallOperation(name string) (Operation, bool) {
	for _, op := range s.Operations {
		if name == "" || op.Name == name {
			return ResolveCallOperation(s, op)
		}
	}
	return Operation{}, false
}
